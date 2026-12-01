package taskgraph

import (
	"fmt"
	"strings"
)

func (n Node) text() string {
	if n.Slug == "" {
		return n.Short
	}
	return n.Slug + " (" + n.Short + ")"
}

// Text renders the graph as indented trees, then one line per problem.
func (g *Graph) Text() string {
	var b strings.Builder
	printed := make([]bool, len(g.Nodes))
	var walk func(v, depth int)
	walk = func(v, depth int) {
		n := g.Nodes[v]
		b.WriteString(strings.Repeat("  ", depth) + n.text())
		if printed[v] {
			b.WriteString("  (above)\n")
			return
		}
		printed[v] = true
		b.WriteString("  " + n.State + "\n")
		for _, d := range n.Dependents {
			walk(d, depth+1)
		}
	}
	for v, n := range g.Nodes {
		if len(n.Deps) == 0 {
			walk(v, 0)
		}
	}
	for v := range g.Nodes {
		if !printed[v] {
			walk(v, 0)
		}
	}
	for _, m := range g.Missing {
		fmt.Fprintf(&b, "missing: %s depends on %s\n", g.Nodes[m.Task].Name(), m.Ref)
	}
	for _, c := range g.Cycles {
		names := make([]string, len(c))
		for i, v := range c {
			names[i] = g.Nodes[v].Name()
		}
		b.WriteString("cycle: " + strings.Join(names, " -> ") + "\n")
	}
	return b.String()
}

var mermaidEscaper = strings.NewReplacer(
	"#", "#35;", `"`, "#quot;", "[", "#91;", "]", "#93;", "{", "#123;", "}", "#125;",
	"<", "#lt;", ">", "#gt;", "|", "#124;", "\r\n", "<br/>", "\n", "<br/>", "\r", "<br/>",
)

// Mermaid renders the graph as a mermaid flowchart. Labels are quoted and
// escaped, so user text cannot break the diagram.
func (g *Graph) Mermaid() string {
	var b strings.Builder
	b.WriteString("flowchart TD\n")
	for i, n := range g.Nodes {
		class := ""
		if n.OnCycle {
			class = ":::cycle"
		}
		fmt.Fprintf(&b, "  n%d[\"%s<br/>%s\"]%s\n", i, mermaidEscaper.Replace(n.Name()), mermaidEscaper.Replace(n.State), class)
	}
	for i, m := range g.Missing {
		fmt.Fprintf(&b, "  m%d[\"%s\"]:::missing\n", i, mermaidEscaper.Replace(m.Ref))
	}
	for i, n := range g.Nodes {
		for _, d := range n.Dependents {
			fmt.Fprintf(&b, "  n%d --> n%d\n", i, d)
		}
	}
	for i, m := range g.Missing {
		fmt.Fprintf(&b, "  m%d --> n%d\n", i, m.Task)
	}
	b.WriteString("  classDef missing stroke-dasharray: 5 5\n")
	b.WriteString("  classDef cycle stroke:#f00,stroke-width:2px\n")
	return b.String()
}

var dotEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\r\n", `\n`, "\n", `\n`, "\r", `\n`)

// Dot renders the graph as a graphviz digraph, with labels quoted and escaped.
func (g *Graph) Dot() string {
	var b strings.Builder
	b.WriteString("digraph tasks {\n")
	for i, n := range g.Nodes {
		attr := ""
		if n.OnCycle {
			attr = ", color=red"
		}
		fmt.Fprintf(&b, "  n%d [label=\"%s\\n%s\"%s];\n", i, dotEscaper.Replace(n.Name()), dotEscaper.Replace(n.State), attr)
	}
	for i, m := range g.Missing {
		fmt.Fprintf(&b, "  m%d [label=\"%s\", style=dashed];\n", i, dotEscaper.Replace(m.Ref))
	}
	for i, n := range g.Nodes {
		for _, d := range n.Dependents {
			fmt.Fprintf(&b, "  n%d -> n%d;\n", i, d)
		}
	}
	for i, m := range g.Missing {
		fmt.Fprintf(&b, "  m%d -> n%d;\n", i, m.Task)
	}
	b.WriteString("}\n")
	return b.String()
}
