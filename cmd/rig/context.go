package main

import (
	"bytes"
	"context"
	"fmt"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AindriuB/rig/internal/git"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/workflow"
)

// Budget limits, in tokens (bytes ÷ 4, rounded up).
const (
	defaultBudget = 1500
	minBudget     = 200
	maxBudget     = 20000
)

// Limits on what one section can gather, whatever the budget.
const (
	commitLimit  = 50
	blobChunk    = 50
	noteTextRune = 120
	overlapShown = 3
)

// ctxSection is one section of the brief: its name and its candidate lines,
// before the budget cuts them.
type ctxSection struct {
	Name    string   `json:"name"`
	Items   []string `json:"items"`
	Omitted int      `json:"omitted"`
	// hidden marks a section the text form does not print: one with no
	// candidates, or one whose heading and "… n more" line do not fit.
	hidden bool
	// rank is the allocation rank of each item; nil means the section's
	// default (Header 1, Body 3, others 4).
	rank []int
}

// ctxOut is the --json shape of `rig context`.
type ctxOut struct {
	Task       string       `json:"task"`
	Budget     int          `json:"budget"`
	Used       int          `json:"used"`
	OverBudget bool         `json:"overBudget"`
	Sections   []ctxSection `json:"sections"`
}

// tokens estimates the tokens in n bytes.
func tokens(n int) int { return (n + 3) / 4 }

// context implements `rig context <task> [--budget n] [--json] [--repo dir]`.
func (a *app) context(ctx context.Context, args []string) int {
	fs := newFlags()
	budgetFlag, repoFlag := fs.str("--budget"), fs.str("--repo")
	ff := addFormatFlags(fs)
	pos, err := fs.parse(args)
	if err != nil {
		return a.fail("context", "%v", err)
	}
	if len(pos) != 1 {
		return a.fail("context", "usage: rig context <task> [--budget <tokens>] [--format text|markdown|json] [--repo <dir>]")
	}
	format, err := ff.resolveArgs(args)
	if err != nil {
		return a.fail("context", "%v", err)
	}
	budget := defaultBudget
	if *budgetFlag != "" {
		n, err := strconv.Atoi(*budgetFlag)
		if err != nil || n < minBudget || n > maxBudget {
			return a.failUsage("context", "--budget must be a whole number from %d to %d", minBudget, maxBudget)
		}
		budget = n
	}
	w, err := a.openWork(ctx, *repoFlag, true)
	if err != nil {
		return a.storeFail("context", err)
	}
	t, err := w.st.Task(ctx, pos[0])
	if err != nil {
		return a.storeFail("context", err)
	}
	secs, err := w.gather(ctx, t)
	if err != nil {
		return a.storeFail("context", err)
	}
	switch format {
	case formatJSON:
		return a.printJSON(fitBudget(t.Short, budget, secs))
	case formatMarkdown:
		_, _ = fmt.Fprint(a.stdout, renderContextMD(fitBudgetIn(markdownLayout, t.Short, budget, markdownSections(secs))))
		return 0
	}
	_, _ = fmt.Fprint(a.stdout, renderContext(fitBudget(t.Short, budget, secs)))
	return 0
}

// gather builds every section's full candidate lines for t. A workflow with
// no owns field gets only the first four sections.
func (w *work) gather(ctx context.Context, t store.Task) ([]ctxSection, error) {
	view, err := w.view(ctx, t)
	if err != nil {
		return nil, err
	}
	findings, err := w.st.Findings(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	notes, err := w.noteSection(ctx, t)
	if err != nil {
		return nil, err
	}
	secs := []ctxSection{
		{Name: "Header", Items: append(w.headerLines(view), w.linkLines(ctx, view)...)},
		{Name: "Body", Items: w.bodyLines(t)},
		w.findingSection(findings),
		notes,
	}
	ownsName := w.ownsField()
	if ownsName == "" {
		return secs, nil
	}
	files, err := w.ownedFiles(ctx, t, ownsName)
	if err != nil {
		return nil, err
	}
	paths, err := w.pathLines(ctx, files)
	if err != nil {
		return nil, err
	}
	overlap, history, err := w.otherTasks(ctx, t, ownsName, files)
	if err != nil {
		return nil, err
	}
	commits, err := w.commitLines(ctx, t, ownsName, files)
	if err != nil {
		return nil, err
	}
	return append(secs,
		ctxSection{Name: "Paths", Items: paths},
		ctxSection{Name: "Overlap", Items: overlap},
		ctxSection{Name: "History", Items: history},
		ctxSection{Name: "Commits", Items: commits},
	), nil
}

// Allocation ranks: what the budget pays for first. Print order is separate.
const (
	rankFixed    = 1 // header, open blocking findings: always in full
	rankDecision = 2 // own decision notes
	rankBody     = 3 // body lines
	rankRest     = 4 // everything else, in print order
)

// rankOf is the allocation rank of item i of s.
func rankOf(s ctxSection, i int) int {
	if i < len(s.rank) {
		return s.rank[i]
	}
	switch s.Name {
	case "Header":
		return rankFixed
	case "Body":
		return rankBody
	}
	return rankRest
}

// fitBudget cuts the sections to the budget. Rank 1 prints in full; then
// decision notes, body lines and every other line are added while they fit,
// keeping room for each section's "… n more" line.
func fitBudget(short string, budget int, secs []ctxSection) ctxOut {
	return fitBudgetIn(textLayout, short, budget, secs)
}

// fitBudgetIn is fitBudget charging the bytes of layout.
func fitBudgetIn(l mdLayout, short string, budget int, secs []ctxSection) ctxOut {
	limit := budget * 4
	sel := make([][]bool, len(secs))
	count := make([]int, len(secs))
	visible := make([]bool, len(secs))
	closed := make([]bool, len(secs))
	for i, s := range secs {
		sel[i] = make([]bool, len(s.Items))
		for j := range s.Items {
			if rankOf(s, j) == rankFixed {
				sel[i][j] = true
				count[i]++
			}
		}
		visible[i] = count[i] > 0
	}
	size := func(i int) int {
		s := secs[i]
		n := len(s.Items)
		if n == 0 || !visible[i] {
			return 0
		}
		sz := len(l.heading(s.Name)) + l.tail
		for j, it := range s.Items {
			if sel[i][j] {
				sz += len(it) + 1
			}
		}
		if count[i] < n {
			sz += len(l.more(s.Name, count[i] > 0, n-count[i]))
		}
		return sz
	}
	// A section with candidates is never hidden: its heading and "… n more"
	// line are reserved, and counted in over.
	for i, s := range secs {
		if len(s.Items) > 0 {
			visible[i] = true
		}
	}
	total := 0
	for i := range secs {
		total += size(i)
	}
	over := total > limit
	for _, rank := range []int{rankDecision, rankBody, rankRest} {
		for i, s := range secs {
			if !visible[i] {
				continue
			}
			for j := range s.Items {
				if closed[i] {
					break
				}
				if sel[i][j] || rankOf(s, j) != rank {
					continue
				}
				before := size(i)
				sel[i][j] = true
				count[i]++
				if delta := size(i) - before; total+delta > limit {
					sel[i][j] = false
					count[i]--
					closed[i] = true
				} else {
					total += delta
				}
			}
		}
	}
	out := ctxOut{Task: short, Budget: budget, OverBudget: over, Used: tokens(total)}
	for i, s := range secs {
		n := len(s.Items)
		cut := ctxSection{Name: s.Name, Items: []string{}, hidden: n == 0 || !visible[i]}
		if n > 0 {
			for j, it := range s.Items {
				if sel[i][j] {
					cut.Items = append(cut.Items, it)
				}
			}
			cut.Omitted = n - len(cut.Items)
		}
		out.Sections = append(out.Sections, cut)
	}
	return out
}

func headingLine(name string) string { return "## " + name + "\n" }
func moreLine(n int) string          { return "… " + strconv.Itoa(n) + " more\n" }

// renderContext prints the cut sections. A hidden section prints nothing.
func renderContext(o ctxOut) string {
	var b strings.Builder
	for _, s := range o.Sections {
		if s.hidden {
			continue
		}
		b.WriteString(headingLine(s.Name))
		for _, it := range s.Items {
			b.WriteString(it + "\n")
		}
		if s.Omitted > 0 {
			b.WriteString(moreLine(s.Omitted))
		}
	}
	return b.String()
}

// headerLines is section 1.
func (w *work) headerLines(v workflow.TaskView) []string {
	st := w.wf.States[v.State]
	action, who := st.Action, st.Who
	if _, ok := w.wf.States[v.State]; !ok {
		action = "unknown-state"
	}
	if who == "" {
		who = workflow.WhoAgent
	}
	lines := []string{
		fmt.Sprintf("%s %s: %s", v.Short, v.Slug, v.Title),
		fmt.Sprintf("state: %s  action: %s  who: %s", v.State, action, who),
	}
	if v.Branch != "" {
		line := "branch: " + v.Branch
		if v.PR > 0 {
			line += "  pr: #" + strconv.Itoa(v.PR)
		}
		lines = append(lines, line)
	} else if v.PR > 0 {
		lines = append(lines, "pr: #"+strconv.Itoa(v.PR))
	}
	var counters []string
	for _, k := range sortedKeys(v.Counters) {
		counters = append(counters, fmt.Sprintf("%s=%d", k, v.Counters[k]))
	}
	counters = append(counters, fmt.Sprintf("openFindings=%d", v.OpenFindings))
	return append(lines, "counters: "+strings.Join(counters, " "))
}

// linkLines are the Header rows for a task's parent and tracker link; a task
// with neither has none.
func (w *work) linkLines(ctx context.Context, v workflow.TaskView) []string {
	var lines []string
	if v.Parent != "" {
		p := v.Parent
		if pt, err := w.st.Task(ctx, v.Parent); err == nil {
			p = pt.Short
		}
		lines = append(lines, "parent: "+p)
	}
	if v.External != nil {
		lines = append(lines, "external: "+externalSummary(v.External))
	}
	return lines
}

// bodyLines is section 2: the body, then each context field that is set.
func (w *work) bodyLines(t store.Task) []string {
	var lines []string
	if body := strings.TrimRight(t.Body, " \t\r\n"); body != "" {
		lines = append(lines, strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n")...)
	}
	for _, name := range sortedKeys(w.wf.Fields) {
		if !w.wf.Fields[name].Context {
			continue
		}
		v, ok := t.Fields[name]
		if !ok {
			continue
		}
		if list := stringList(v); list != nil {
			lines = append(lines, name+": "+strings.Join(list, ", "))
		} else if s := fmt.Sprint(v); s != "" && s != "[]" {
			lines = append(lines, name+": "+s)
		}
	}
	return lines
}

// findingSection is section 3 with each finding ranked: open blocking ones
// are fixed, the rest are filler.
func (w *work) findingSection(findings []store.Finding) ctxSection {
	lines := w.findingLines(findings)
	sec := ctxSection{Name: "Findings", Items: lines, rank: make([]int, len(lines))}
	i := 0
	for _, f := range w.openFindings(findings) {
		sec.rank[i] = rankRest
		if w.wf.Blocking(f.Severity) {
			sec.rank[i] = rankFixed
		}
		i++
	}
	return sec
}

// noteSection is section 4: this task's own notes, newest first, decisions
// ranked ahead of the body.
func (w *work) noteSection(ctx context.Context, t store.Task) (ctxSection, error) {
	ns, err := w.st.Notes(ctx, store.NoteFilter{Task: t.ID})
	if err != nil {
		return ctxSection{}, err
	}
	sec := ctxSection{Name: "Notes", Items: make([]string, 0, len(ns)), rank: make([]int, 0, len(ns))}
	for _, n := range ns {
		sec.Items = append(sec.Items, fmt.Sprintf("%s %s: %s", n.Short, n.Kind, oneLine(n.Text)))
		r := rankRest
		if n.Kind == "decision" {
			r = rankDecision
		}
		sec.rank = append(sec.rank, r)
	}
	return sec, nil
}

// openFindings is the open findings, blocking severities first, in the order
// findingLines prints them.
func (w *work) openFindings(findings []store.Finding) []store.Finding {
	var open []store.Finding
	for _, f := range findings {
		if f.Status == store.StatusOpen {
			open = append(open, f)
		}
	}
	sort.SliceStable(open, func(i, j int) bool {
		return w.wf.Blocking(open[i].Severity) && !w.wf.Blocking(open[j].Severity)
	})
	return open
}

// findingLines is section 3: open findings, blocking severities first, then
// in the order they were added.
func (w *work) findingLines(findings []store.Finding) []string {
	open := w.openFindings(findings)
	lines := make([]string, 0, len(open))
	for _, f := range open {
		line := fmt.Sprintf("%s %s %s", f.Short, f.Severity, oneLine(f.Summary))
		if f.Path != "" {
			line += " (" + f.Path + ")"
		}
		lines = append(lines, line)
	}
	return lines
}

// ownsField is the name of the workflow's owns:true paths field, or "".
func (w *work) ownsField() string {
	for _, name := range sortedKeys(w.wf.Fields) {
		if f := w.wf.Fields[name]; f.Owns && f.Type == workflow.TypePaths {
			return name
		}
	}
	return ""
}

// ownedFiles lists the tracked files t's owns field matches.
func (w *work) ownedFiles(ctx context.Context, t store.Task, ownsName string) ([]string, error) {
	return w.repo.LsFiles(ctx, globSpecs(stringList(t.Fields[ownsName])))
}

// globSpecs turns paths into ":(top,glob)" pathspecs, dropping empty ones and
// any that is absolute or leaves the repository.
func globSpecs(paths []string) []string {
	var specs []string
	for _, p := range paths {
		p = path.Clean(filepath.ToSlash(strings.TrimSpace(p)))
		if p == "." || p == ".." || strings.HasPrefix(p, "../") || strings.HasPrefix(p, "/") || filepath.IsAbs(p) {
			continue // outside the repository, or the whole of it
		}
		specs = append(specs, ":(top,glob)"+p)
	}
	return specs
}

// pathLines is section 4: each file with its line count.
func (w *work) pathLines(ctx context.Context, files []string) ([]string, error) {
	var lines []string
	for start := 0; start < len(files); start += blobChunk {
		end := min(start+blobChunk, len(files))
		specs := make([]string, 0, end-start)
		for _, f := range files[start:end] {
			specs = append(specs, ":"+f)
		}
		blobs, err := w.repo.ReadBlobs(ctx, specs)
		if err != nil {
			return nil, err
		}
		for i, b := range blobs {
			lines = append(lines, fmt.Sprintf("%s (%d lines)", files[start+i], countLines(b.Data)))
		}
	}
	return lines, nil
}

// countLines counts the lines in data: newline-terminated lines plus a final
// unterminated one. Data with a NUL byte is binary and counts as 0.
func countLines(data []byte) int {
	if bytes.IndexByte(data, 0) >= 0 {
		return 0
	}
	n := bytes.Count(data, []byte{'\n'})
	if len(data) > 0 && data[len(data)-1] != '\n' {
		n++
	}
	return n
}

// otherTasks builds sections 5 and 6 from the other tasks whose owned files
// meet files.
func (w *work) otherTasks(ctx context.Context, t store.Task, ownsName string, files []string) (overlap, history []string, err error) {
	if len(files) == 0 {
		return nil, nil, nil
	}
	mine := map[string]bool{}
	for _, f := range files {
		mine[f] = true
	}
	all, err := w.st.Tasks(ctx, store.TaskFilter{})
	if err != nil {
		return nil, nil, err
	}
	type entry struct {
		when time.Time
		id   string
		line string
	}
	var hist []entry
	for _, o := range all {
		if o.ID == t.ID {
			continue
		}
		theirs, err := w.repo.LsFiles(ctx, globSpecs(stringList(o.Fields[ownsName])))
		if err != nil {
			continue // another task's bad paths must not fail this brief
		}
		var shared []string
		for _, f := range theirs {
			if mine[f] {
				shared = append(shared, f)
			}
		}
		if len(shared) == 0 {
			continue
		}
		if st, ok := w.wf.States[o.State]; !ok || !st.Final {
			shown := shared
			if len(shown) > overlapShown {
				shown = append(append([]string{}, shown[:overlapShown]...), fmt.Sprintf("+%d more", len(shared)-overlapShown))
			}
			overlap = append(overlap, fmt.Sprintf("%s %s [%s] %s", o.Short, o.Slug, o.State, strings.Join(shown, ", ")))
		}
		fs, err := w.st.Findings(ctx, o.ID)
		if err != nil {
			return nil, nil, err
		}
		for _, f := range fs {
			if f.Status == store.StatusOpen || (f.Path != "" && !mine[stripLine(f.Path)]) {
				continue
			}
			hist = append(hist, entry{f.Updated, f.ID, fmt.Sprintf("%s finding %s %s %s: %s", o.Short, f.Short, f.Severity, f.Status, oneLine(f.Summary))})
		}
		ns, err := w.st.Notes(ctx, store.NoteFilter{Task: o.ID})
		if err != nil {
			return nil, nil, err
		}
		for _, n := range ns {
			hist = append(hist, entry{n.Created, n.ID, fmt.Sprintf("%s note %s %s: %s", o.Short, n.Short, n.Kind, oneLine(n.Text))})
		}
	}
	sort.Strings(overlap)
	sort.SliceStable(hist, func(i, j int) bool {
		if !hist[i].when.Equal(hist[j].when) {
			return hist[i].when.After(hist[j].when)
		}
		return hist[i].id > hist[j].id
	})
	for _, h := range hist {
		history = append(history, h.line)
	}
	return overlap, history, nil
}

// stripLine drops a trailing ":<digits>" line number from a finding path.
func stripLine(p string) string {
	i := strings.LastIndexByte(p, ':')
	if i < 0 || i == len(p)-1 {
		return p
	}
	for _, c := range p[i+1:] {
		if c < '0' || c > '9' {
			return p
		}
	}
	return p[:i]
}

// commitLines is section 7: the last commits on the default branch touching
// the task's owns globs (passed as globs, so a wide match cannot overflow the
// command line). files only says whether anything is owned.
func (w *work) commitLines(ctx context.Context, t store.Task, ownsName string, files []string) ([]string, error) {
	if len(files) == 0 {
		return nil, nil
	}
	branch, err := w.repo.DefaultBranch(ctx)
	if err != nil || branch == "" {
		return nil, err
	}
	rev := branch
	if ok, err := w.repo.BranchExists(ctx, branch); err != nil {
		return nil, err
	} else if !ok {
		rev = "refs/remotes/origin/" + branch
		if ok, err := w.repo.RefExists(ctx, rev); err != nil || !ok {
			return nil, err // no such ref: leave Commits empty
		}
	}
	specs := globSpecs(stringList(t.Fields[ownsName]))
	cs, err := w.repo.LogPaths(ctx, rev, specs, commitLimit)
	if err != nil {
		return nil, err
	}
	return commitStrings(cs), nil
}

func commitStrings(cs []git.CommitInfo) []string {
	lines := make([]string, 0, len(cs))
	for _, c := range cs {
		lines = append(lines, c.SHA[:min(7, len(c.SHA))]+" "+c.Subject)
	}
	return lines
}

// stringList reads a field value that is a list of strings; nil otherwise.
func stringList(v any) []string {
	switch x := v.(type) {
	case []string:
		return x
	case []any:
		out := make([]string, 0, len(x))
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			} else {
				out = append(out, fmt.Sprint(e))
			}
		}
		return out
	}
	return nil
}

// oneLine is s on one line, cut to noteTextRune runes.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > noteTextRune {
		r := []rune(s)
		s = string(r[:noteTextRune]) + "…"
	}
	return s
}

// sortedKeys returns m's keys in order.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
