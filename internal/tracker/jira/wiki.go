package jira

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// Wiki markup -> Markdown

var (
	wikiHeadingRE = regexp.MustCompile(`^h([1-6])\.\s+(.*)$`)
	wikiListRE    = regexp.MustCompile(`^([*#-]+)\s+(.*)$`)
	wikiCodeRE    = regexp.MustCompile(`^\{(code|noformat)(?::([^}]*))?\}\s*(.*)$`)
	wikiRuleRE    = regexp.MustCompile(`^-{4,}$`)
	wikiMacroRE   = regexp.MustCompile(`^\{(color|anchor|panel|quote)(:[^}]*)?\}`)
)

// wikiToMarkdown converts Jira wiki markup (a Server/Data Center description
// or comment) to Markdown.
func wikiToMarkdown(src string) string {
	src = strings.ReplaceAll(src, wikiEscape, "")
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(src, "\r\n", "\n"), "\r", "\n"), "\n")
	var out []string
	num := map[int]int{} // ordered-list counter per depth
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if t := strings.TrimSpace(line); !wikiListRE.MatchString(t) || strings.HasPrefix(t, "--") {
			clear(num)
		}
		if m := wikiCodeRE.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			tag := m[1]
			lang := ""
			if tag == "code" {
				lang = strings.TrimSpace(strings.SplitN(m[2], "|", 2)[0])
				if strings.Contains(lang, "=") { // {code:title=x}
					lang = ""
				}
			}
			var code []string
			rest := m[3]
			closeTag := "{" + tag + "}"
			if k := strings.Index(rest, closeTag); k >= 0 { // one-line block
				code = append(code, rest[:k])
			} else {
				if rest != "" {
					code = append(code, rest)
				}
				for i++; i < len(lines); i++ {
					if k := strings.Index(lines[i], closeTag); k >= 0 {
						if k > 0 {
							code = append(code, lines[i][:k])
						}
						break
					}
					code = append(code, lines[i])
				}
			}
			out = append(out, "```"+lang)
			out = append(out, code...)
			out = append(out, "```")
			continue
		}
		trim := strings.TrimSpace(line)
		switch {
		case wikiHeadingRE.MatchString(trim):
			m := wikiHeadingRE.FindStringSubmatch(trim)
			out = append(out, strings.Repeat("#", int(m[1][0]-'0'))+" "+wikiInline(m[2]))
		case strings.HasPrefix(trim, "bq. "):
			out = append(out, "> "+wikiInline(strings.TrimPrefix(trim, "bq. ")))
		case trim == "{quote}":
			var q []string
			for i++; i < len(lines) && strings.TrimSpace(lines[i]) != "{quote}"; i++ {
				q = append(q, "> "+wikiInline(lines[i]))
			}
			out = append(out, q...)
		case wikiRuleRE.MatchString(trim):
			out = append(out, "---")
		case wikiListRE.MatchString(trim) && !strings.HasPrefix(trim, "--"):
			m := wikiListRE.FindStringSubmatch(trim)
			marker := m[1]
			depth := len(marker) - 1
			bullet := "-"
			for d := range num {
				if d > depth {
					delete(num, d)
				}
			}
			if marker[len(marker)-1] == '#' {
				num[depth]++
				bullet = fmt.Sprintf("%d.", num[depth])
			} else {
				delete(num, depth)
			}
			out = append(out, strings.Repeat("  ", depth)+bullet+" "+wikiInline(m[2]))
		default:
			out = append(out, wikiInline(strings.TrimRight(line, " \t")))
		}
	}
	return unescapeWiki(strings.TrimSpace(strings.Join(out, "\n")))
}

// wikiEscape stands for the backslash of a wiki escape until unescapeWiki
// keeps or drops it.
const wikiEscape = "\x00"

var wikiUnescaper = strings.NewReplacer(`\{`, wikiEscape+`{`, `\[`, wikiEscape+`[`, `\*`, wikiEscape+`*`, `\_`, wikiEscape+`_`)

// unescapeWiki drops the wiki escapes of each paragraph, heading, list item or
// quote that means the same without them, and keeps all of them in the others.
func unescapeWiki(md string) string {
	var drop []bool // one per wikiEscape, in order
	decide := func(marked string, ok bool) {
		for range strings.Count(marked, wikiEscape) {
			drop = append(drop, ok)
		}
	}
	for _, b := range parseMarkdown(md) {
		switch b.kind {
		case blockList:
			for _, it := range b.items {
				decide(it.text, sameInline(it.text))
			}
		case blockCode: // a backslash is literal in code
			decide(strings.Join(b.lines, "\n"), false)
		default:
			text := strings.Join(b.lines, "\n")
			decide(text, sameInline(text) && (b.kind != blockPara || !startsListItem(b.lines)))
		}
	}
	parts := strings.Split(md, wikiEscape)
	var out strings.Builder
	out.WriteString(parts[0])
	for i, p := range parts[1:] {
		if i >= len(drop) || !drop[i] {
			out.WriteByte('\\')
		}
		out.WriteString(p)
	}
	return out.String()
}

// sameInline reports whether marked has the same spans without its escapes.
func sameInline(marked string) bool {
	return slices.Equal(parseInline(strings.ReplaceAll(marked, wikiEscape, `\`)),
		parseInline(strings.ReplaceAll(marked, wikiEscape, "")))
}

// startsListItem reports whether dropping the escapes makes a line a list item.
// It trims as acceptance does, which also strips a no-break space.
func startsListItem(lines []string) bool {
	isItem := func(line, escape string) bool {
		return itemMarkerRE.MatchString(strings.TrimSpace(strings.ReplaceAll(line, wikiEscape, escape)))
	}
	return slices.ContainsFunc(lines, func(l string) bool { return isItem(l, "") && !isItem(l, `\`) })
}

// wikiInline converts the inline marks of one wiki line to Markdown, with a
// wikiEscape for the backslash of each escape.
func wikiInline(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); {
		rest := s[i:]
		switch {
		case strings.HasPrefix(rest, "{{"):
			if j := strings.Index(rest[2:], "}}"); j >= 0 {
				b.WriteString("`" + rest[2:2+j] + "`")
				i += j + 4
				continue
			}
		case strings.HasPrefix(rest, `\\`):
			b.WriteString("\n")
			i += 2
			continue
		case len(rest) > 1 && rest[0] == '\\' && strings.IndexByte("{[*_", rest[1]) >= 0:
			// An escaped character is plain text: it opens nothing.
			b.WriteString(wikiEscape + rest[1:2])
			i += 2
			continue
		case rest[0] == '{':
			if m := wikiMacroRE.FindString(rest); m != "" {
				i += len(m)
				continue
			}
		case rest[0] == '[':
			if j := strings.IndexByte(rest, ']'); j > 1 {
				inner := rest[1:j]
				switch {
				case strings.HasPrefix(inner, "~"):
					b.WriteString("@" + inner[1:])
					i += j + 1
					continue
				case strings.Contains(inner, "|"):
					text, href, _ := strings.Cut(inner, "|")
					href, _, _ = strings.Cut(href, "|")
					text = wikiUnescaper.Replace(text)
					if strings.Contains(href, "://") || strings.HasPrefix(href, "mailto:") {
						b.WriteString("[" + text + "](" + href + ")")
						i += j + 1
						continue
					}
				case strings.Contains(inner, "://"):
					b.WriteString("[" + inner + "](" + inner + ")")
					i += j + 1
					continue
				}
			}
		case rest[0] == '*' || rest[0] == '_':
			if end := wikiEmphasisEnd(s, i); end > 0 {
				mark := "**"
				if rest[0] == '_' {
					mark = "*"
				}
				b.WriteString(mark + wikiInline(s[i+1:end]) + mark)
				i = end + 1
				continue
			}
		}
		_, size := utf8.DecodeRuneInString(rest)
		b.WriteString(rest[:size])
		i += size
	}
	return b.String()
}

// wikiEmphasisEnd returns the index of the marker closing the one at s[i], or
// -1. The opening marker follows a non-word character, other than an unescaped
// copy of itself, and precedes a non-space; the closing one follows a non-space, is not escaped and precedes a non-word
// character.
func wikiEmphasisEnd(s string, i int) int {
	c := s[i]
	if i+1 >= len(s) || s[i+1] == ' ' {
		return -1
	}
	if i > 0 {
		if r, _ := utf8.DecodeLastRuneInString(s[:i]); unicode.IsLetter(r) || unicode.IsDigit(r) || r == rune(c) && !wikiEscaped(s, i-1) {
			return -1
		}
	}
	for j := i + 2; j < len(s); j++ {
		if s[j] != c || s[j-1] == ' ' || wikiEscaped(s, j) {
			continue
		}
		if j+1 < len(s) {
			if r, _ := utf8.DecodeRuneInString(s[j+1:]); unicode.IsLetter(r) || unicode.IsDigit(r) {
				continue
			}
		}
		return j
	}
	return -1
}

// wikiEscaped reports whether an odd number of backslashes precedes s[i]; a
// pair of them is a line break.
func wikiEscaped(s string, i int) bool {
	n := 0
	for n < i && s[i-1-n] == '\\' {
		n++
	}
	return n%2 == 1
}

// ---------------------------------------------------------------------------
// Markdown -> wiki markup

// markdownToWiki converts Markdown to Jira wiki markup for a v2 comment body.
func markdownToWiki(md string) string {
	var out []string
	for _, b := range parseMarkdown(md) {
		switch b.kind {
		case blockPara:
			out = append(out, wikiSpans(strings.Join(b.lines, "\n")))
		case blockHeading:
			out = append(out, fmt.Sprintf("h%d. %s", b.level, wikiSpans(b.lines[0])))
		case blockCode:
			head := "{code}"
			if b.lang != "" {
				head = "{code:" + b.lang + "}"
			}
			out = append(out, head+"\n"+strings.Join(b.lines, "\n")+"\n{code}")
		case blockQuote:
			out = append(out, "{quote}\n"+wikiSpans(strings.Join(b.lines, "\n"))+"\n{quote}")
		case blockList:
			var lines []string
			var kinds []byte
			for _, it := range b.items {
				d := it.depth
				if d > len(kinds) {
					d = len(kinds)
				}
				kinds = kinds[:d]
				if it.ordered {
					kinds = append(kinds, '#')
				} else {
					kinds = append(kinds, '*')
				}
				lines = append(lines, string(kinds)+" "+wikiSpans(it.text))
			}
			out = append(out, strings.Join(lines, "\n"))
		}
	}
	return strings.Join(out, "\n\n")
}

var wikiEscaper = strings.NewReplacer(`{`, `\{`, `[`, `\[`, `*`, `\*`, `_`, `\_`)

func wikiSpans(s string) string {
	var b strings.Builder
	for _, sp := range parseInline(s) {
		var t string
		switch {
		case sp.code:
			t = "{{" + sp.text + "}}"
		default:
			t = wikiEscaper.Replace(sp.text)
			if core := strings.TrimSpace(t); core != "" {
				lead := t[:strings.Index(t, core)] //nolint:gocritic // core is strings.TrimSpace(t), always a substring of t, so Index is >= 0
				trail := t[len(lead)+len(core):]
				if sp.bold {
					core = "*" + core + "*"
				}
				if sp.italic {
					core = "_" + core + "_"
				}
				if sp.strike {
					core = "-" + core + "-"
				}
				t = lead + core + trail
			}
		}
		if sp.href != "" {
			t = "[" + strings.TrimSpace(t) + "|" + sp.href + "]"
		}
		b.WriteString(t)
	}
	return b.String()
}
