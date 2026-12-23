package task

import (
	"errors"
	"fmt"
	"strings"

	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/workflow"
)

// escapeLines writes a value into the edit file: a line that starts with "#"
// or "\" gets one extra leading "\", so no value line can read as a heading.
// unescapeLines is its inverse: a line starting with "\" loses one.
func escapeLines(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "#") || strings.HasPrefix(l, `\`) {
			lines[i] = `\` + l
		}
	}
	return strings.Join(lines, "\n")
}

func unescapeLines(s string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimPrefix(l, `\`)
	}
	return strings.Join(lines, "\n")
}

// editTitle is the title as the edit file's first line holds it: one line.
func editTitle(t store.Task) string {
	return strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(t.Title)
}

// editSection is the text of one "## <name>" section as EditFile writes it.
// render writes the values workflow.EditListText does not.
func editSection(wf *workflow.Workflow, t store.Task, name string, render func(any) string) string {
	v := t.Body
	if name != "body" {
		var ok bool
		if v, ok = workflow.EditListText(wf.Fields[name], t.Fields[name]); !ok {
			v = render(t.Fields[name])
		}
	}
	return escapeLines(strings.Trim(v, "\n"))
}

// EditFile renders the task as the Markdown the editor gets: the title, then
// a "## body" section and one "## <field>" section per workflow field. Value
// lines are escaped (see escapeLines), so only a heading rig wrote can split
// the file.
func EditFile(wf *workflow.Workflow, t store.Task, render func(any) string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", editTitle(t))
	for _, n := range append([]string{"body"}, sortedNames(wf.Fields)...) {
		fmt.Fprintf(&b, "\n## %s\n\n%s\n", n, editSection(wf, t, n, render))
	}
	return b.String()
}

// ParseEdit reads an edit file back into the values that changed. A value
// changed when its section's text differs from the text EditFile wrote for
// it, not when it differs from the stored value, so a value that does not
// survive the round trip (trailing spaces, a newline in a title, CRLF) is left
// alone unless the user touched it. A section that is missing leaves its field
// alone.
func ParseEdit(wf *workflow.Workflow, t store.Task, text string, render func(any) string) (map[string]any, error) {
	changed, _, err := ParseEditPlain(wf, t, text, render)
	return changed, err
}

// ParseEditPlain is ParseEdit, and also gives the item of each changed paths
// field whose section held a plain value (see workflow.PlainPathItem).
func ParseEditPlain(wf *workflow.Workflow, t store.Task, text string, render func(any) string) (changed map[string]any, plain map[string]string, err error) {
	known := map[string]bool{"body": true}
	for n := range wf.Fields {
		known[n] = true
	}
	// An editor that saves CRLF changed no value: compare in LF, as EditFile
	// writes it, and keep the stored value's own CRLFs out of the comparison.
	text = strings.ReplaceAll(text, "\r\n", "\n")
	title, sawTitle := "", false
	sections := map[string][]string{}
	cur := ""
	for _, l := range strings.Split(text, "\n") {
		if name, ok := strings.CutPrefix(l, "## "); ok && known[strings.TrimSpace(name)] {
			cur = strings.TrimSpace(name)
			if _, dup := sections[cur]; dup {
				return nil, nil, fmt.Errorf("section %q appears twice", cur)
			}
			sections[cur] = []string{}
			continue
		}
		if cur == "" {
			if h, ok := strings.CutPrefix(l, "# "); ok && !sawTitle {
				title, sawTitle = strings.TrimRight(h, "\r"), true
			} else if strings.TrimSpace(l) != "" && !sawTitle {
				return nil, nil, errors.New("the first line must be \"# <title>\"")
			}
			continue
		}
		sections[cur] = append(sections[cur], l)
	}
	if !sawTitle || strings.TrimSpace(title) == "" {
		return nil, nil, errors.New("the title line \"# <title>\" is missing or empty")
	}
	changed, plain = map[string]any{}, map[string]string{}
	if title != editTitle(t) {
		changed["title"] = strings.TrimSpace(title)
	}
	for n, ls := range sections {
		raw := strings.Trim(strings.Join(ls, "\n"), "\n")
		// The section as EditFile wrote it (with its line end), in LF.
		if raw == strings.Trim(strings.ReplaceAll(editSection(wf, t, n, render)+"\n", "\r\n", "\n"), "\n") {
			continue
		}
		raw = unescapeLines(raw)
		if n == "body" {
			changed[n] = raw
			continue
		}
		f := wf.Fields[n]
		if f.Type != workflow.TypeText {
			raw = strings.TrimSpace(raw)
		}
		v, err := workflow.ParseFieldValue(f, raw)
		if err != nil {
			return nil, nil, fmt.Errorf("section %q: %w", n, err)
		}
		if !SameValue(CurrentValue(t, n), v) {
			changed[n] = v
			if item, ok := workflow.PlainPathItem(f, raw); ok {
				plain[n] = item
			}
		}
	}
	return changed, plain, nil
}
