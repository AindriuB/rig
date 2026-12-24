package workflow

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

// ParseFieldValue reads a command-line value for a field of type f.Type:
//
//   - string, text: the value as given;
//   - int: a decimal integer; bool: true or false (and strconv's other
//     spellings);
//   - enum: one of f.Values;
//   - list, paths, tasks: trimmed, empty is an empty list and a leading "["
//     starts a JSON array of strings. Else a list or paths value is one item,
//     and a tasks value is split at commas, empty items dropped.
//
// The result is a string, int, bool or []string, ready to record.
func ParseFieldValue(f Field, raw string) (any, error) {
	switch f.Type {
	case TypeString, TypeText:
		return raw, nil
	case TypeInt:
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("%q is not an integer", raw)
		}
		return n, nil
	case TypeBool:
		b, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return nil, fmt.Errorf("%q is not true or false", raw)
		}
		return b, nil
	case TypeEnum:
		if !slices.Contains(f.Values, raw) {
			return nil, fmt.Errorf("%q is not one of %s", raw, strings.Join(f.Values, ", "))
		}
		return raw, nil
	case TypeList, TypePaths, TypeTasks:
		var items []string
		if text := strings.TrimSpace(raw); strings.HasPrefix(text, "[") {
			if err := json.Unmarshal([]byte(text), &items); err != nil {
				return nil, fmt.Errorf("%q is not a JSON array of strings", raw)
			}
		} else {
			parts := []string{text}
			if f.Type == TypeTasks {
				parts = strings.Split(text, ",")
			}
			for _, s := range parts {
				if s = strings.TrimSpace(s); s != "" {
					items = append(items, s)
				}
			}
		}
		if items == nil {
			items = []string{}
		}
		if err := ValidateFieldValue(f, items); err != nil {
			return nil, err
		}
		return items, nil
	}
	return nil, fmt.Errorf("unknown field type %q", f.Type)
}

// PlainPathItem is the one item ParseFieldValue stores for a plain value of a
// paths field. ok is false for any other type, a JSON array and an empty value.
func PlainPathItem(f Field, raw string) (item string, ok bool) {
	item = strings.TrimSpace(raw)
	if f.Type != TypePaths || item == "" || strings.HasPrefix(item, "[") {
		return "", false
	}
	return item, true
}

// EditListText is the edit-file text of a stored list or paths value, which
// ParseFieldValue reads back as the same items. ok is false for any other
// type or value.
func EditListText(f Field, v any) (text string, ok bool) {
	if f.Type != TypeList && f.Type != TypePaths {
		return "", false
	}
	var items []string
	switch l := v.(type) {
	case []string:
		items = l
	case []any:
		for _, e := range l {
			s, isString := e.(string)
			if !isString {
				return "", false
			}
			items = append(items, s)
		}
	default:
		return "", false
	}
	if len(items) == 0 {
		return "", true
	}
	// A CR goes into JSON: ParseEditPlain reads CRLF as LF.
	if s := items[0]; len(items) == 1 && s != "" && s == strings.TrimSpace(s) &&
		!strings.HasPrefix(s, "[") && !strings.Contains(s, "\r") {
		return s, true
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(items); err != nil {
		return "", false
	}
	return strings.TrimSuffix(b.String(), "\n"), true
}

// ValidateFieldValue checks that v, as ParseFieldValue gives it or as it
// reads back from JSON, has the type field f declares.
func ValidateFieldValue(f Field, v any) error {
	switch f.Type {
	case TypeString, TypeText:
		if _, ok := v.(string); !ok {
			return fmt.Errorf("want a string, got %T", v)
		}
	case TypeInt:
		switch n := v.(type) {
		case int:
		case float64:
			if n != math.Trunc(n) || math.IsInf(n, 0) {
				return fmt.Errorf("%v is not an integer", n)
			}
		default:
			return fmt.Errorf("want an integer, got %T", v)
		}
	case TypeBool:
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("want true or false, got %T", v)
		}
	case TypeEnum:
		s, ok := v.(string)
		if !ok || !slices.Contains(f.Values, s) {
			return fmt.Errorf("%v is not one of %s", v, strings.Join(f.Values, ", "))
		}
	case TypeList, TypePaths, TypeTasks:
		var items []string
		switch l := v.(type) {
		case []string:
			items = l
		case []any:
			for _, e := range l {
				s, ok := e.(string)
				if !ok {
					return fmt.Errorf("list item %v is not a string", e)
				}
				items = append(items, s)
			}
		default:
			return fmt.Errorf("want a list of strings, got %T", v)
		}
		if f.Type != TypeList {
			for _, s := range items {
				if strings.TrimSpace(s) == "" {
					return fmt.Errorf("a %s item is empty", f.Type)
				}
			}
		}
	default:
		return fmt.Errorf("unknown field type %q", f.Type)
	}
	return nil
}
