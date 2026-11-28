package jira

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// Markdown -> blocks and inline spans (shared by the ADF and wiki writers)

type blockKind int

const (
	blockPara blockKind = iota
	blockHeading
	blockCode
	blockList
	blockQuote
)

type listItem struct {
	depth   int
	ordered bool
	text    string
}

type mdBlock struct {
	kind  blockKind
	level int      // heading level
	lang  string   // code language
	lines []string // paragraph, code or quote lines
	items []listItem
}

var (
	headingRE  = regexp.MustCompile(`^(#{1,6})\s+(.*?)\s*#*\s*$`)
	listItemRE = regexp.MustCompile(`^([ \t]*)([-*+]|\d+[.)])\s+(.*)$`)
	fenceRE    = regexp.MustCompile("^\\s*```\\s*([A-Za-z0-9_+.#-]*)\\s*$")
)

// parseMarkdown splits Markdown into blocks.
func parseMarkdown(src string) []mdBlock {
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(src, "\r\n", "\n"), "\r", "\n"), "\n")
	var blocks []mdBlock
	var para []string
	flush := func() {
		if len(para) > 0 {
			blocks = append(blocks, mdBlock{kind: blockPara, lines: para})
			para = nil
		}
	}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if m := fenceRE.FindStringSubmatch(line); m != nil {
			flush()
			var code []string
			for i++; i < len(lines) && !fenceRE.MatchString(lines[i]); i++ {
				code = append(code, lines[i])
			}
			blocks = append(blocks, mdBlock{kind: blockCode, lang: m[1], lines: code})
			continue
		}
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		if m := headingRE.FindStringSubmatch(line); m != nil {
			flush()
			blocks = append(blocks, mdBlock{kind: blockHeading, level: len(m[1]), lines: []string{m[2]}})
			continue
		}
		if m := listItemRE.FindStringSubmatch(line); m != nil {
			flush()
			if n := len(blocks); n > 0 && blocks[n-1].kind == blockList && lastBlockEndedAt(blocks, i, lines) {
				blocks[n-1].items = append(blocks[n-1].items, newListItem(m, &blocks[n-1]))
			} else {
				b := mdBlock{kind: blockList}
				b.items = append(b.items, newListItem(m, &b))
				blocks = append(blocks, b)
			}
			continue
		}
		if strings.HasPrefix(line, ">") {
			flush()
			// Strip every quote level in one pass: ADF cannot nest quotes.
			text := line
			for strings.HasPrefix(text, ">") {
				text = strings.TrimPrefix(strings.TrimPrefix(text, ">"), " ")
			}
			if n := len(blocks); n > 0 && blocks[n-1].kind == blockQuote && i > 0 && strings.HasPrefix(lines[i-1], ">") {
				blocks[n-1].lines = append(blocks[n-1].lines, text)
			} else {
				blocks = append(blocks, mdBlock{kind: blockQuote, lines: []string{text}})
			}
			continue
		}
		para = append(para, strings.TrimRight(line, " \t"))
	}
	flush()
	return blocks
}

// lastBlockEndedAt reports whether the previous line was a list item, so a
// list item after a blank line starts a new list.
func lastBlockEndedAt(_ []mdBlock, i int, lines []string) bool {
	return i > 0 && listItemRE.MatchString(lines[i-1])
}

// newListItem derives the nesting depth of a list line from its indent,
// relative to the items already in b.
func newListItem(m []string, b *mdBlock) listItem {
	indent := 0
	for _, r := range m[1] {
		if r == '\t' {
			indent += 2
		} else {
			indent++
		}
	}
	depth := 0
	if n := len(b.items); n > 0 {
		prev := b.items[n-1]
		prevIndent := prev.depth * 2
		switch {
		case indent > prevIndent:
			depth = prev.depth + 1
		default:
			depth = prev.depth
			for depth > 0 && indent < depth*2 {
				depth--
			}
		}
	}
	return listItem{depth: depth, ordered: m[2][0] >= '0' && m[2][0] <= '9', text: m[3]}
}

// span is a run of inline text with its marks.
type span struct {
	text   string
	bold   bool
	italic bool
	strike bool
	code   bool
	href   string
}

// parseInline splits one line (or several joined by "\n") of Markdown into
// spans. An unmatched marker is literal text.
func parseInline(s string) []span { return inlineSpans(s, span{}) }

func inlineSpans(s string, base span) []span {
	var out []span
	var lit strings.Builder
	emit := func(sp span) {
		if sp.text != "" {
			out = append(out, sp)
		}
	}
	flush := func() {
		sp := base
		sp.text = lit.String()
		lit.Reset()
		emit(sp)
	}
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s) && strings.IndexByte("\\`*_[]()#+-.!~{}<>|", s[i+1]) >= 0:
			lit.WriteByte(s[i+1])
			i += 2
			continue
		case c == '`':
			if j := strings.IndexByte(s[i+1:], '`'); j > 0 {
				flush()
				sp := base
				sp.text, sp.code = s[i+1:i+1+j], true
				emit(sp)
				i += j + 2
				continue
			}
		case c == '[':
			if txt, href, n, ok := mdLink(s[i:]); ok {
				flush()
				inner := base
				inner.href = href
				out = append(out, inlineSpans(txt, inner)...)
				i += n
				continue
			}
		case strings.HasPrefix(s[i:], "**"), strings.HasPrefix(s[i:], "~~"):
			mark := s[i : i+2]
			if j := strings.Index(s[i+2:], mark); j > 0 {
				flush()
				inner := base
				if mark == "**" {
					inner.bold = true
				} else {
					inner.strike = true
				}
				out = append(out, inlineSpans(s[i+2:i+2+j], inner)...)
				i += j + 4
				continue
			}
		case c == '*' || c == '_':
			if closeAt := emphasisEnd(s, i); closeAt > 0 {
				flush()
				inner := base
				inner.italic = true
				out = append(out, inlineSpans(s[i+1:closeAt], inner)...)
				i = closeAt + 1
				continue
			}
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		lit.WriteString(s[i : i+size])
		i += size
	}
	flush()
	return out
}

// emphasisEnd returns the index of the marker closing the one at s[i], or -1.
// An opening marker needs a non-space after it and, for '_', a non-word before
// it, so snake_case stays literal.
func emphasisEnd(s string, i int) int {
	c := s[i]
	if i+1 >= len(s) || s[i+1] == ' ' || s[i+1] == c {
		return -1
	}
	if c == '_' && i > 0 {
		if r, _ := utf8.DecodeLastRuneInString(s[:i]); unicode.IsLetter(r) || unicode.IsDigit(r) {
			return -1
		}
	}
	for j := i + 2; j < len(s); j++ {
		if s[j] != c || s[j-1] == ' ' || s[j-1] == '\\' {
			continue
		}
		if j+1 < len(s) && s[j+1] == c {
			continue
		}
		if c == '_' && j+1 < len(s) {
			if r, _ := utf8.DecodeRuneInString(s[j+1:]); unicode.IsLetter(r) || unicode.IsDigit(r) {
				continue
			}
		}
		return j
	}
	return -1
}

// mdLink parses "[text](href)" at the start of s and returns the number of
// bytes it spans.
func mdLink(s string) (text, href string, n int, ok bool) {
	depth := 0
	end := -1
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '[':
			depth++
		case ']':
			depth--
			if depth == 0 {
				end = i
			}
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 || end+1 >= len(s) || s[end+1] != '(' {
		return "", "", 0, false
	}
	closeIdx := strings.IndexByte(s[end+2:], ')')
	if closeIdx < 0 {
		return "", "", 0, false
	}
	href = strings.TrimSpace(s[end+2 : end+2+closeIdx])
	if href == "" || strings.ContainsAny(href, " \t\n") {
		return "", "", 0, false
	}
	return s[1:end], href, end + 3 + closeIdx, true
}
