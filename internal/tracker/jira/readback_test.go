package jira

import (
	"slices"
	"strings"
	"testing"

	"github.com/AindriuB/rig/internal/tracker"
)

// readBack creates an issue on a stub and returns it as Create and as Issue read it.
func readBack(t *testing.T, version int, ni tracker.NewIssue) (created, read tracker.Issue) {
	t.Helper()
	a := adapter(t, newStub(t, version), func(c *Config) { c.AcceptanceField = "customfield_10100" })
	ni.Type, ni.Title = "Task", "T"
	created, err := a.Create(ctx, ni)
	if err != nil {
		t.Fatal(err)
	}
	read, err = a.Issue(ctx, created.Key)
	if err != nil {
		t.Fatal(err)
	}
	return created, read
}

// AC1
func TestReadBackCriteria(t *testing.T) {
	for _, c := range []string{
		`a_b_c`,
		`https://e.io/a_b_c`,
		`2 * 3 is 6`,
		`arr[0] is`,
		`[x] done`,
		`returns {code:"X"}`,
		`internal/** matches`,
		`{color:red} stays`,
		`RIG_HOOK_NAME is set`,
		`a  b   c`,
		"a\tb",
		"`a_b` is code",
		`**bold** word`,
		`**a*b** and a_b`,
		`see [the docs](https://e.io/a_b)`,
		`see [a_b](https://e.io/p)`,
	} {
		for _, v := range []int{2, 3} {
			created, read := readBack(t, v, tracker.NewIssue{Acceptance: []string{c}})
			want := []string{c}
			if !slices.Equal(created.Acceptance, want) || !slices.Equal(read.Acceptance, want) {
				t.Errorf("v%d %q: Create = %q, Issue = %q", v, c, created.Acceptance, read.Acceptance)
			}
		}
	}
}

// A v2 create keeps the escaped star before bold text.
func TestReadBackCriterionEscapedStarBeforeBold(t *testing.T) {
	want := []string{`\***x** y`}
	created, read := readBack(t, 2, tracker.NewIssue{Acceptance: want})
	if !slices.Equal(created.Acceptance, want) || !slices.Equal(read.Acceptance, want) {
		t.Errorf("Create = %q, Issue = %q, want %q", created.Acceptance, read.Acceptance, want)
	}
}

// AC2
func TestReadBackCriterionLineBreak(t *testing.T) {
	sent := []string{"  one \t\n\n  two  words\r\nthree\rfour \n", "next", "last"}
	want := []string{"one two  words three four", "next", "last"}
	for _, v := range []int{2, 3} {
		_, read := readBack(t, v, tracker.NewIssue{Acceptance: sent})
		if !slices.Equal(read.Acceptance, want) {
			t.Errorf("v%d acceptance = %q, want %q", v, read.Acceptance, want)
		}
	}
}

// AC3
func TestReadBackDescription(t *testing.T) {
	body := strings.Join([]string{
		"Set a_b_c here, 2 * 3 and {color:red} as text.",
		"## A_b [c]",
		"- x_y\n- {quote}",
		"> q_r {code}",
	}, "\n\n")
	created, read := readBack(t, 2, tracker.NewIssue{Body: body})
	if created.Description != body || read.Description != body {
		t.Errorf("description:\n Create %q\n Issue  %q\n want   %q", created.Description, read.Description, body)
	}
}

// AC4: wiki text a person may have written in Jira.
func TestReadBackWikiEscapes(t *testing.T) {
	for in, want := range map[string]string{
		// The backslashes stay where dropping them would change the meaning.
		`\*x\*`:            `\*x\*`,
		`\_x\_`:            `\_x\_`,
		`\*\*x\*\*`:        `\*\*x\*\*`,
		`a\_b and \*x\*`:   `a\_b and \*x\*`,
		`\[a](https://x)`:  `\[a](https://x)`,
		"`a\\_b` c\\_d":    "`a\\_b` c\\_d",
		`*a\*`:             `*a\*`,
		`{{a\_b}} c\_d`:    "`a\\_b` c_d",
		`C:\dir\file a\_b`: `C:\dir\file a_b`,
		// An escaped character opens nothing and loses nothing.
		`\{color:red}x\{color}`: `{color:red}x{color}`,
		`\{{not code}}`:         `{{not code}}`,
		`\[a|https://e.io]`:     `[a|https://e.io]`,
		`\[~jdoe]`:              `[~jdoe]`,
		`*a \* b*`:              `**a * b**`,
		`_a\_b_`:                `*a_b*`,
		`[a\_b|https://e.io]`:   `[a_b](https://e.io)`,
		`[\*x\*|https://e.io]`:  `[\*x\*](https://e.io)`,
		// An escaped marker just before markup does not switch it off.
		`\**Note:* prices exclude VAT`: `\***Note:** prices exclude VAT`,
		`\__x_`:                        `_*x*`,
		// An unescaped one still does.
		`a**x*`: `a**x*`,
		// Unescaped markup reads as before.
		`*x*`:                     `**x**`,
		`_x_`:                     `*x*`,
		`{color:red}x{color}`:     `x`,
		`[a|https://e.io/p]`:      `[a](https://e.io/p)`,
		`[https://e.io/a\_b]`:     `[https://e.io/a\_b](https://e.io/a\_b)`,
		"one\\\\two a\\_b":        "one\ntwo a_b",
		`h2. a\_b`:                `## a_b`,
		`bq. a\_b`:                `> a_b`,
		"{quote}\na\\_b\n{quote}": `> a_b`,
		"{code}\na\\_b\n{code}":   "```\na\\_b\n```",
	} {
		if got := wikiToMarkdown(in); got != want {
			t.Errorf("wikiToMarkdown(%q) = %q, want %q", in, got, want)
		}
	}
}

// AC8: a paragraph keeps or drops its backslashes as a whole, and alone.
func TestReadBackWikiParagraphs(t *testing.T) {
	in := "\\*.go\n\\*.md\n\na\\_b\nc\\_d\n\n\\*a\nb\\*\n\n* e\\_f\nbq. g\\_h"
	want := "\\*.go\n\\*.md\n\na_b\nc_d\n\n\\*a\nb\\*\n\n- e_f\n> g_h"
	if got := wikiToMarkdown(in); got != want {
		t.Errorf("wikiToMarkdown(%q) = %q, want %q", in, got, want)
	}
}

// AC9: a star that would start a list item stays escaped.
func TestReadBackWikiListStar(t *testing.T) {
	for in, want := range map[string]string{
		`\* text`:        `\* text`,
		`a\\\* text`:     "a\n\\* text",
		"a\n  \\* text":  "a\n  \\* text",
		"a\n\u00a0\\* b": "a\n\u00a0\\* b",
		`h2. a\\\* text`: "## a\n\\* text",
		// Inside a list item, quote or heading it starts nothing.
		`* \* text`: `- * text`,
		`bq. \* x`:  `> * x`,
		`h2. \* x`:  `## * x`,
	} {
		if got := wikiToMarkdown(in); got != want {
			t.Errorf("wikiToMarkdown(%q) = %q, want %q", in, got, want)
		}
	}
	got, err := (&Adapter{}).acceptance([]byte(`"\\* Required"`), v2)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{`\* Required`}; !slices.Equal(got, want) {
		t.Errorf("acceptance = %q, want %q", got, want)
	}
}

// AC10: stars beside a tab or no-break space do not become emphasis.
func TestReadBackCriterionStarsAndTabs(t *testing.T) {
	sent := []string{
		"cron\t*\t*\t*\t*\t*",
		"2\t*\t3\t*\t4",
		"cron\u00a0*\u00a0*\u00a0*\u00a0*\u00a0*",
		"2\u00a0*\u00a03\u00a0*\u00a04",
		"a\t_\tb\t_\tc",
		"a\tb",
	}
	want := []string{"cron * * * * *", "2 * 3 * 4", "cron * * * * *", "2 * 3 * 4", "a _ b _ c", "a\tb"}
	for _, v := range []int{2, 3} {
		created, read := readBack(t, v, tracker.NewIssue{Acceptance: sent})
		if !slices.Equal(created.Acceptance, want) || !slices.Equal(read.Acceptance, want) {
			t.Errorf("v%d: Create = %q, Issue = %q, want %q", v, created.Acceptance, read.Acceptance, want)
		}
	}
}

// AC11: a pair of backslashes is a line break and escapes nothing after it.
func TestReadBackWikiDoubleBackslash(t *testing.T) {
	if got, want := wikiToMarkdown(`*a\\*`), "**a\n**"; got != want {
		t.Errorf("wikiToMarkdown = %q, want %q", got, want)
	}
}
