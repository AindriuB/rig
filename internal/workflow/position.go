package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// node is one value of a JSON document with the byte offset it starts at.
// Objects keep their keys, with the offset of each key, in file order.
type node struct {
	kind   byte // 'o'bject, 'a'rray, 's'tring, 'n'umber, 'b'ool, 'z' null
	off    int
	text   string // a string's value, a number's literal
	keys   []string
	keyOff []int
	vals   []*node // an object's values, or an array's elements
}

type posError struct {
	off int
	msg string
}

func (e *posError) Error() string { return e.msg }

const maxDepth = 10000

type treeParser struct {
	data  []byte
	i     int
	depth int
}

// buildTree parses exactly one JSON value, recording offsets.
func buildTree(data []byte) (*node, error) {
	p := &treeParser{data: data}
	n, err := p.value()
	if err != nil {
		return nil, err
	}
	p.space()
	if p.i < len(p.data) {
		return nil, &posError{p.i, "trailing data after the JSON value"}
	}
	return n, nil
}

func (p *treeParser) space() {
	for p.i < len(p.data) {
		switch p.data[p.i] {
		case ' ', '\t', '\r', '\n':
			p.i++
		default:
			return
		}
	}
}

func (p *treeParser) fail(msg string) error {
	if p.i >= len(p.data) {
		return &posError{len(p.data), "unexpected end of JSON input"}
	}
	return &posError{p.i, msg}
}

func (p *treeParser) value() (*node, error) {
	p.space()
	if p.i >= len(p.data) {
		return nil, p.fail("")
	}
	start := p.i
	switch c := p.data[p.i]; {
	case c == '{' || c == '[':
		p.depth++
		if p.depth > maxDepth {
			return nil, p.fail("exceeded maximum nesting depth")
		}
		defer func() { p.depth-- }()
		if c == '{' {
			return p.object()
		}
		return p.array()
	case c == '"':
		s, err := p.str()
		if err != nil {
			return nil, err
		}
		return &node{kind: 's', off: start, text: s}, nil
	case c == '-' || (c >= '0' && c <= '9'):
		for p.i < len(p.data) && strings.IndexByte("+-.eE0123456789", p.data[p.i]) >= 0 {
			p.i++
		}
		return &node{kind: 'n', off: start, text: string(p.data[start:p.i])}, nil
	}
	for lit, kind := range map[string]byte{"true": 'b', "false": 'b', "null": 'z'} {
		if strings.HasPrefix(string(p.data[p.i:min(len(p.data), p.i+len(lit))]), lit) {
			p.i += len(lit)
			return &node{kind: kind, off: start, text: lit}, nil
		}
	}
	return nil, p.fail(fmt.Sprintf("invalid character %q looking for beginning of value", rune(p.data[p.i])))
}

func (p *treeParser) str() (string, error) {
	start := p.i
	p.i++
	for p.i < len(p.data) {
		switch p.data[p.i] {
		case '\\':
			p.i += 2
			continue
		case '"':
			p.i++
			var s string
			if err := json.Unmarshal(p.data[start:p.i], &s); err != nil {
				return "", &posError{start, "invalid string"}
			}
			return s, nil
		}
		p.i++
	}
	p.i = len(p.data)
	return "", p.fail("")
}

func (p *treeParser) object() (*node, error) {
	n := &node{kind: 'o', off: p.i}
	p.i++
	p.space()
	if p.i < len(p.data) && p.data[p.i] == '}' {
		p.i++
		return n, nil
	}
	for {
		p.space()
		if p.i >= len(p.data) || p.data[p.i] != '"' {
			return nil, p.fail("invalid character looking for beginning of object key string")
		}
		keyOff := p.i
		k, err := p.str()
		if err != nil {
			return nil, err
		}
		p.space()
		if p.i >= len(p.data) || p.data[p.i] != ':' {
			return nil, p.fail("invalid character after object key")
		}
		p.i++
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		n.keys, n.keyOff, n.vals = append(n.keys, k), append(n.keyOff, keyOff), append(n.vals, v)
		p.space()
		if p.i < len(p.data) && p.data[p.i] == ',' {
			p.i++
			continue
		}
		if p.i < len(p.data) && p.data[p.i] == '}' {
			p.i++
			return n, nil
		}
		return nil, p.fail("invalid character after object key:value pair")
	}
}

func (p *treeParser) array() (*node, error) {
	n := &node{kind: 'a', off: p.i}
	p.i++
	p.space()
	if p.i < len(p.data) && p.data[p.i] == ']' {
		p.i++
		return n, nil
	}
	for {
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		n.vals = append(n.vals, v)
		p.space()
		if p.i < len(p.data) && p.data[p.i] == ',' {
			p.i++
			continue
		}
		if p.i < len(p.data) && p.data[p.i] == ']' {
			p.i++
			return n, nil
		}
		return nil, p.fail("invalid character after array element")
	}
}

// lineCol converts a byte offset to a 1-based line and a 1-based column that
// counts characters.
func lineCol(data []byte, off int) (line, col int) {
	off = max(0, min(off, len(data)))
	line = 1 + strings.Count(string(data[:off]), "\n")
	start := strings.LastIndexByte(string(data[:off]), '\n') + 1
	return line, utf8.RuneCount(data[start:off]) + 1
}

// positions maps JSON paths, spelt as Problem.Path is, to the byte offset of
// the value there.
type positions map[string]int

func (n *node) index(path string, into positions) {
	into[path] = n.off
	switch n.kind {
	case 'o':
		for i, k := range n.keys {
			p := k
			if path != "" {
				p = path + "." + k
			}
			n.vals[i].index(p, into)
		}
	case 'a':
		for i, v := range n.vals {
			v.index(fmt.Sprintf("%s[%d]", path, i), into)
		}
	}
}

// locate returns the offset of the value at path or, when the file has none
// (a missing key), of the nearest enclosing value that it has.
func (ps positions) locate(path string) int {
	for {
		if off, ok := ps[path]; ok {
			return off
		}
		switch {
		case path == "":
			return 0
		case strings.HasSuffix(path, "]") && strings.LastIndexByte(path, '[') >= 0:
			// A name may itself end in "]" with no "[" (states."b]"), so
			// only trim an index when there is one.
			path = path[:strings.LastIndexByte(path, '[')]
		default:
			path = path[:max(strings.LastIndexByte(path, '.'), 0)]
		}
	}
}

// parseError says where in data the decoder's error err is, as text; ok is
// false when it cannot tell.
func parseError(data []byte, err error) (string, bool) {
	at := func(off int) string {
		l, c := lineCol(data, off)
		return fmt.Sprintf("line %d, column %d", l, c)
	}
	var syn *json.SyntaxError
	switch {
	case errors.As(err, &syn):
		off := max(0, min(int(syn.Offset)-1, len(data)))
		for off > 0 && off < len(data) && !utf8.RuneStart(data[off]) {
			off--
		}
		return fmt.Sprintf("%s (%s)", syn.Error(), at(off)), true
	case errors.Is(err, io.ErrUnexpectedEOF):
		return fmt.Sprintf("unexpected end of JSON input (%s)", at(len(data))), true
	}
	tree, terr := buildTree(data)
	var pe *posError
	if errors.As(terr, &pe) {
		return fmt.Sprintf("%s (%s)", pe.msg, at(pe.off)), true
	}
	if terr != nil {
		return "", false
	}
	var w Workflow
	f := checkShape(tree, reflect.TypeOf(w), "")
	if f == nil {
		return "", false
	}
	out := fmt.Sprintf("%s (%s)", f.head, at(f.off))
	if f.suggestion != "" {
		out += fmt.Sprintf("; did you mean %q?", f.suggestion)
	}
	return out, true
}

// evalActorObject is EvalActor without its UnmarshalJSON, for shape checks.
type evalActorObject EvalActor

// shapeFault is the first place a document does not fit the Go type.
type shapeFault struct {
	head       string
	off        int
	suggestion string
}

var (
	stateListType = reflect.TypeOf(StateList(nil))
	gateType      = reflect.TypeOf(Gate{})
	rawType       = reflect.TypeOf(json.RawMessage(nil))
	evalActorType = reflect.TypeOf(EvalActor{})
)

func kindName(n *node) string {
	return map[byte]string{'o': "an object", 'a': "a list", 's': "a string", 'n': "a number", 'b': "a boolean", 'z': "null"}[n.kind]
}

func wrongType(n *node, path, want string) *shapeFault {
	head := fmt.Sprintf("%s is %s; want %s", path, kindName(n), want)
	return &shapeFault{head: head, off: n.off}
}

func jsonName(f reflect.StructField) string {
	tag := f.Tag.Get("json")
	if tag == "-" || !f.IsExported() {
		return ""
	}
	name, _, _ := strings.Cut(tag, ",")
	if name == "" {
		name = f.Name
	}
	return name
}

// checkShape walks n in file order against t and returns the first unknown
// key or value of the wrong type, as encoding/json would refuse it.
func checkShape(n *node, t reflect.Type, path string) *shapeFault {
	if n.kind == 'z' || t == rawType {
		return nil
	}
	join := func(k string) string {
		if path == "" {
			return k
		}
		return path + "." + k
	}
	switch t {
	case evalActorType:
		// A name, or an object with the fields of EvalActor.
		if n.kind == 's' {
			return nil
		}
		return checkShape(n, reflect.TypeOf(evalActorObject{}), path)
	case gateType:
		if n.kind != 'o' {
			return wrongType(n, path, "an object")
		}
		return nil
	case stateListType:
		switch n.kind {
		case 's':
			return nil
		case 'a':
			for i, v := range n.vals {
				if v.kind != 's' && v.kind != 'z' {
					return wrongType(v, fmt.Sprintf("%s[%d]", path, i), "a string")
				}
			}
			return nil
		}
		return wrongType(n, path, "a string or a list of strings")
	}
	switch t.Kind() {
	case reflect.Pointer:
		return checkShape(n, t.Elem(), path)
	case reflect.String:
		if n.kind != 's' {
			return wrongType(n, path, "a string")
		}
	case reflect.Bool:
		if n.kind != 'b' {
			return wrongType(n, path, "true or false")
		}
	case reflect.Int:
		if n.kind != 'n' {
			return wrongType(n, path, "an integer")
		}
		if _, err := strconv.ParseInt(n.text, 10, 64); err != nil {
			return wrongType(n, path, "an integer")
		}
	case reflect.Slice:
		if n.kind != 'a' {
			return wrongType(n, path, "a list")
		}
		for i, v := range n.vals {
			if f := checkShape(v, t.Elem(), fmt.Sprintf("%s[%d]", path, i)); f != nil {
				return f
			}
		}
	case reflect.Map:
		if n.kind != 'o' {
			return wrongType(n, path, "an object")
		}
		for i, k := range n.keys {
			if f := checkShape(n.vals[i], t.Elem(), join(k)); f != nil {
				return f
			}
		}
	case reflect.Struct:
		if n.kind != 'o' {
			return wrongType(n, path, "an object")
		}
		fields := map[string]reflect.Type{}
		var names []string
		for i := 0; i < t.NumField(); i++ {
			if name := jsonName(t.Field(i)); name != "" {
				fields[name] = t.Field(i).Type
				names = append(names, name)
			}
		}
		sort.Strings(names)
		for i, k := range n.keys {
			ft, ok := fields[k]
			if !ok {
				for _, name := range names {
					if strings.EqualFold(name, k) {
						ft, ok = fields[name], true
					}
				}
			}
			if !ok {
				head := fmt.Sprintf("unknown key %q at %s", k, join(k))
				return &shapeFault{head: head, off: n.keyOff[i], suggestion: closest(k, names)}
			}
			if f := checkShape(n.vals[i], ft, join(k)); f != nil {
				return f
			}
		}
	}
	return nil
}
