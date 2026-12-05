package main

import (
	"slices"
	"strings"
	"unicode"

	"github.com/AindriuB/rig/internal/errcode"
)

// outFormat is how a command prints its result.
type outFormat int

const (
	formatText outFormat = iota
	formatMarkdown
	formatJSON
)

// formatFlags is the --format flag and its aliases --json and --markdown.
type formatFlags struct {
	format   *string
	asJSON   *bool
	markdown *bool
}

// addFormatFlags registers --format, --json and --markdown on fs.
func addFormatFlags(fs *flagSet) *formatFlags {
	return &formatFlags{format: fs.str("--format"), asJSON: fs.boolean("--json"), markdown: fs.boolean("--markdown")}
}

// resolve returns the format the flags ask for: text when none is given. An
// unknown value, or two different formats, is an error.
func (f *formatFlags) resolve() (outFormat, error) {
	var got []outFormat
	if *f.format != "" {
		switch *f.format {
		case "text":
			got = append(got, formatText)
		case "markdown":
			got = append(got, formatMarkdown)
		case "json":
			got = append(got, formatJSON)
		default:
			return formatText, errcode.Usagef("unknown --format %q (want text, markdown or json)", *f.format)
		}
	}
	if *f.asJSON {
		got = append(got, formatJSON)
	}
	if *f.markdown {
		got = append(got, formatMarkdown)
	}
	for _, g := range got {
		if g != got[0] {
			return formatText, errcode.Usagef("--format, --json and --markdown name different formats")
		}
	}
	if len(got) == 0 {
		return formatText, nil
	}
	return got[0], nil
}

// resolveArgs is resolve for a command given args: --format repeated with
// different values is an error too, which the flag parser alone would hide
// by keeping the last one.
func (f *formatFlags) resolveArgs(args []string) (outFormat, error) {
	_, vals, err := splitRepeated(args, []string{"--format"}, []string{"--repo", "--budget", "--state"})
	if err != nil {
		return formatText, err
	}
	for _, v := range vals["--format"] {
		if v != vals["--format"][0] {
			return formatText, errcode.Usagef("--format given with different values %s", slices.Compact(slices.Clone(vals["--format"])))
		}
	}
	return f.resolve()
}

// taskName names a task in text: the slug first with the short id beside
// it, or the short id alone when the task has no slug.
func taskName(slug, short string) string {
	if slug == "" {
		return short
	}
	return slug + " (" + short + ")"
}

// maxTitleRunes is the longest finding title.
const maxTitleRunes = 60

// findingTitle is a finding summary up to its first ". " or maxTitleRunes
// runes, whichever is shorter. A cut inside a word backs up to the word
// boundary and ends in an ellipsis.
func findingTitle(summary string) string {
	s := strings.TrimSpace(summary)
	if i := strings.Index(s, ". "); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	r := []rune(s)
	if len(r) <= maxTitleRunes {
		return s
	}
	cut := r[:maxTitleRunes]
	if !unicode.IsSpace(r[maxTitleRunes]) {
		for k := len(cut) - 1; k > 0; k-- {
			if unicode.IsSpace(cut[k]) {
				cut = cut[:k]
				break
			}
		}
	}
	return strings.TrimRight(string(cut), " \t\n.,;:") + "…"
}

// findingName names a finding in text: its title with the short id beside it.
func findingName(summary, short string) string {
	return findingTitle(summary) + " (" + short + ")"
}

// findingFull is the line that follows a finding's name when the title is
// shorter than the summary: the whole summary, indented four spaces. It is
// empty when the title is the whole summary.
func findingFull(summary string) string {
	s := strings.TrimSpace(summary)
	t := findingTitle(summary)
	if t == s {
		return ""
	}
	return "    " + s + "\n"
}
