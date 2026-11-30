package jira

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
)

// The text conversions cover one subset: paragraphs, headings, bullet and
// ordered lists (nested), fenced code blocks, block quotes, and the inline
// marks bold, italic, code and links. Anything else becomes its plain text.

// ---------------------------------------------------------------------------
// Atlassian Document Format -> Markdown

type adfNode struct {
	Version int       `json:"version,omitempty"` // 1, on the doc node only
	Type    string    `json:"type"`
	Text    string    `json:"text,omitempty"`
	Attrs   *adfAttrs `json:"attrs,omitempty"`
	Marks   []adfMark `json:"marks,omitempty"`
	Content []adfNode `json:"content,omitempty"`
}

type adfAttrs struct {
	Level    int    `json:"level,omitempty"`
	Language string `json:"language,omitempty"`
	Order    int    `json:"order,omitempty"`
	URL      string `json:"url,omitempty"`
	// ShortName and Text name an emoji or a mention.
	ShortName string `json:"shortName,omitempty"`
	Display   string `json:"text,omitempty"`
}

type adfMark struct {
	Type  string `json:"type"`
	Attrs *struct {
		Href string `json:"href,omitempty"`
	} `json:"attrs,omitempty"`
}

// adfToMarkdown converts an ADF document (the JSON of a Cloud description or
// comment) to Markdown. A value that is not a document is treated as an empty
// description; a JSON string is returned as it is.
func adfToMarkdown(raw json.RawMessage) (string, error) {
	raw = []byte(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return "", nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", fmt.Errorf("jira: decode text: %w", err)
		}
		return s, nil
	}
	var doc adfNode
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", fmt.Errorf("jira: decode document: %w", err)
	}
	return strings.TrimSpace(adfBlocks(doc.Content, 0)), nil
}

// adfBlocks renders sibling block nodes separated by a blank line.
func adfBlocks(nodes []adfNode, depth int) string {
	var parts []string
	for _, n := range nodes {
		if s := adfBlock(n, depth); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n\n")
}

func adfBlock(n adfNode, depth int) string {
	switch n.Type {
	case "paragraph":
		return adfInlines(n.Content)
	case "heading":
		level := 1
		if n.Attrs != nil && n.Attrs.Level >= 1 && n.Attrs.Level <= 6 {
			level = n.Attrs.Level
		}
		return strings.Repeat("#", level) + " " + adfInlines(n.Content)
	case "bulletList", "orderedList":
		return adfList(n, depth)
	case "codeBlock":
		lang := ""
		if n.Attrs != nil {
			lang = n.Attrs.Language
		}
		return "```" + lang + "\n" + adfPlain(n.Content) + "\n```"
	case "blockquote":
		inner := adfBlocks(n.Content, depth)
		lines := strings.Split(inner, "\n")
		for i, l := range lines {
			lines[i] = strings.TrimRight("> "+l, " ")
		}
		return strings.Join(lines, "\n")
	case "rule":
		return "---"
	case "text", "hardBreak", "mention", "emoji", "inlineCard":
		return adfInlines([]adfNode{n})
	}
	// An unknown block (a panel, a table, a media group): its text.
	var parts []string
	for _, c := range n.Content {
		if s := adfBlock(c, depth); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n")
}

func adfList(n adfNode, depth int) string {
	start := 1
	if n.Type == "orderedList" && n.Attrs != nil && n.Attrs.Order > 0 {
		start = n.Attrs.Order
	}
	var lines []string
	for i, item := range n.Content {
		marker := "-"
		if n.Type == "orderedList" {
			marker = fmt.Sprintf("%d.", start+i)
		}
		indent := strings.Repeat("  ", depth)
		var head []string
		var nested []string
		for _, c := range item.Content {
			switch c.Type {
			case "bulletList", "orderedList":
				nested = append(nested, adfList(c, depth+1))
			default:
				if s := adfBlock(c, depth+1); s != "" {
					head = append(head, s)
				}
			}
		}
		text := strings.Join(head, " ")
		lines = append(lines, strings.TrimRight(indent+marker+" "+strings.ReplaceAll(text, "\n", " "), " "))
		lines = append(lines, nested...)
	}
	return strings.Join(lines, "\n")
}

func adfPlain(nodes []adfNode) string {
	var b strings.Builder
	for _, n := range nodes {
		switch n.Type {
		case "hardBreak":
			b.WriteString("\n")
		default:
			b.WriteString(n.Text)
			b.WriteString(adfPlain(n.Content))
		}
	}
	return b.String()
}

func adfInlines(nodes []adfNode) string {
	var b strings.Builder
	for _, n := range nodes {
		switch n.Type {
		case "text":
			b.WriteString(adfMarked(n))
		case "hardBreak":
			b.WriteString("\n")
		case "mention":
			if n.Attrs != nil && n.Attrs.Display != "" {
				b.WriteString(n.Attrs.Display)
			}
		case "emoji":
			if n.Attrs != nil {
				if n.Attrs.Display != "" {
					b.WriteString(n.Attrs.Display)
				} else {
					b.WriteString(n.Attrs.ShortName)
				}
			}
		case "inlineCard":
			if n.Attrs != nil {
				b.WriteString(n.Attrs.URL)
			}
		default:
			b.WriteString(n.Text)
			b.WriteString(adfInlines(n.Content))
		}
	}
	return b.String()
}

// adfMarked wraps a text node in the Markdown of its marks. Spaces at the
// edges stay outside the markers, which CommonMark requires.
func adfMarked(n adfNode) string {
	core := strings.TrimSpace(n.Text)
	if core == "" {
		return n.Text
	}
	lead := n.Text[:len(n.Text)-len(strings.TrimLeftFunc(n.Text, unicode.IsSpace))]
	trail := n.Text[len(strings.TrimRightFunc(n.Text, unicode.IsSpace)):]
	href := ""
	for _, m := range n.Marks {
		switch m.Type {
		case "code":
			core = "`" + core + "`"
		case "strong":
			core = "**" + core + "**"
		case "em":
			core = "*" + core + "*"
		case "strike":
			core = "~~" + core + "~~"
		case "link":
			if m.Attrs != nil {
				href = m.Attrs.Href
			}
		}
	}
	if href != "" {
		core = "[" + core + "](" + href + ")"
	}
	return lead + core + trail
}

// ---------------------------------------------------------------------------
// Markdown -> ADF

// markdownToADF converts Markdown to an ADF document value for a v3 comment
// body. The document always has at least one paragraph.
func markdownToADF(md string) adfNode {
	doc := adfNode{Version: 1, Type: "doc", Content: blocksToADF(parseMarkdown(md))}
	if len(doc.Content) == 0 {
		doc.Content = []adfNode{{Type: "paragraph", Content: []adfNode{}}}
	}
	return doc
}

func blocksToADF(blocks []mdBlock) []adfNode {
	var out []adfNode
	for _, b := range blocks {
		switch b.kind {
		case blockPara:
			out = append(out, adfNode{Type: "paragraph", Content: adfSpans(strings.Join(b.lines, "\n"))})
		case blockHeading:
			out = append(out, adfNode{Type: "heading", Attrs: &adfAttrs{Level: b.level}, Content: adfSpans(b.lines[0])})
		case blockCode:
			n := adfNode{Type: "codeBlock"}
			if b.lang != "" {
				n.Attrs = &adfAttrs{Language: b.lang}
			}
			if code := strings.Join(b.lines, "\n"); code != "" {
				n.Content = []adfNode{{Type: "text", Text: code}}
			}
			out = append(out, n)
		case blockQuote:
			qb := parseMarkdown(strings.Join(b.lines, "\n"))
			for i := range qb {
				// ADF allows no heading inside a quote: render it bold.
				if qb[i].kind == blockHeading {
					qb[i] = mdBlock{kind: blockPara, lines: []string{"**" + qb[i].lines[0] + "**"}}
				}
			}
			inner := blocksToADF(qb)
			if len(inner) == 0 {
				inner = []adfNode{{Type: "paragraph", Content: []adfNode{}}}
			}
			out = append(out, adfNode{Type: "blockquote", Content: inner})
		case blockList:
			out = append(out, adfListFrom(b.items)...)
		}
	}
	return out
}

// adfListFrom builds nested lists from flat items; each run of one list kind
// becomes its own top-level list.
func adfListFrom(items []listItem) []adfNode {
	var lists []adfNode
	for i := 0; i < len(items); {
		var list adfNode
		list, i = adfListAt(items, i, items[i].depth)
		lists = append(lists, list)
	}
	return lists
}

func adfListAt(items []listItem, i, depth int) (adfNode, int) {
	list := adfNode{Type: "bulletList"}
	if items[i].ordered {
		list.Type = "orderedList"
		list.Attrs = &adfAttrs{Order: 1}
	}
	for i < len(items) && items[i].depth >= depth {
		if items[i].depth > depth {
			// A deeper item with no parent item at this depth: attach to the last.
			var sub adfNode
			sub, i = adfListAt(items, i, items[i].depth)
			if n := len(list.Content); n > 0 {
				list.Content[n-1].Content = append(list.Content[n-1].Content, sub)
			} else {
				list.Content = append(list.Content, adfNode{Type: "listItem", Content: []adfNode{sub}})
			}
			continue
		}
		if items[i].ordered != (list.Type == "orderedList") {
			break
		}
		it := adfNode{Type: "listItem", Content: []adfNode{{Type: "paragraph", Content: adfSpans(items[i].text)}}}
		list.Content = append(list.Content, it)
		i++
	}
	return list, i
}

func adfSpans(s string) []adfNode {
	out := []adfNode{}
	for _, sp := range parseInline(s) {
		// A newline inside a span becomes a hard break.
		for k, part := range strings.Split(sp.text, "\n") {
			if k > 0 {
				out = append(out, adfNode{Type: "hardBreak"})
			}
			if part == "" {
				continue
			}
			n := adfNode{Type: "text", Text: part}
			// ADF allows code beside link only; Jira refuses any other pair.
			if sp.code {
				n.Marks = append(n.Marks, adfMark{Type: "code"})
			} else {
				if sp.bold {
					n.Marks = append(n.Marks, adfMark{Type: "strong"})
				}
				if sp.italic {
					n.Marks = append(n.Marks, adfMark{Type: "em"})
				}
				if sp.strike {
					n.Marks = append(n.Marks, adfMark{Type: "strike"})
				}
			}
			if sp.href != "" {
				m := adfMark{Type: "link"}
				m.Attrs = &struct {
					Href string `json:"href,omitempty"`
				}{Href: sp.href}
				n.Marks = append(n.Marks, m)
			}
			out = append(out, n)
		}
	}
	return out
}
