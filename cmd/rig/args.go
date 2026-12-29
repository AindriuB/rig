package main

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/AindriuB/rig/internal/errcode"
)

// flagSet is a strict flag parser: a flag it was not told about is an error,
// never a positional and never ignored.
type flagSet struct {
	strs  map[string]*string
	bools map[string]*bool
	given []string // string flags seen by parse, in order
}

func newFlags() *flagSet {
	return &flagSet{strs: map[string]*string{}, bools: map[string]*bool{}}
}

func (f *flagSet) str(name string) *string {
	v := new(string)
	f.strs[name] = v
	return v
}

func (f *flagSet) boolean(name string) *bool {
	v := new(bool)
	f.bools[name] = v
	return v
}

// knownOptions is every option any rig command defines. An unknown option is
// named in an error only when it is one of these (a real flag used on a
// command that lacks it): any other argument may be a secret typed in the
// wrong place, typos included. A test fails when a flag a command registers
// is missing here, whether it is registered with str/boolean or named in a
// []string literal handed to splitRepeated or takeRepeated.
var knownOptions = map[string]bool{
	"--actor": true, "--all": true, "--apply": true, "--base": true, "--blocking": true,
	"--body": true, "--body-file": true, "--branch": true, "--budget": true, "--check": true,
	"--children": true, "--claim": true, "--comment": true, "--commit": true, "--draft": true, "--dropped": true, "--event": true,
	"--criterion": true, "--dry-run": true, "--evidence": true, "--expect": true, "--fetch": true,
	"--field": true, "--findings": true, "--flake": true, "--force": true, "--format": true,
	"--from": true, "--global": true, "--graph": true, "--head": true, "--help": true,
	"--history": true, "--if-linked": true, "--ignore": true, "--include": true, "--include-ignored": true,
	"--json": true, "--keep": true, "--key": true, "--kind": true, "--label": true,
	"--limit": true, "--local": true, "--markdown": true, "--min-age": true, "--mine": true,
	"--mode": true, "--no-open-files-check": true, "--no-sizes": true, "--notes": true, "--offline": true,
	"--once": true, "--online": true, "--out": true, "--parent": true, "--pat": true,
	"--path": true, "--pid": true, "--pr": true, "--query": true, "--range": true,
	"--reason": true, "--release-on-refusal": true, "--repo": true, "--role": true,
	"--roots": true, "--run": true, "--session": true, "--severity": true, "--sha": true, "--since": true,
	"--show-origin": true, "--skip": true, "--slug": true, "--spec": true, "--stage": true,
	"--state": true, "--status": true, "--store": true, "--summary": true, "--task": true,
	"--task-file": true, "--template": true, "--text": true, "--title": true, "--to": true,
	"--token": true, "--tree": true, "--url": true, "--user": true, "--verdict": true,
	"--agent": true, "--agent-type": true, "--cache-read": true, "--cache-write": true,
	"--cache-write-1h": true, "--cache-write-5m": true, "--input": true, "--model": true,
	"--output": true, "--reasoning": true, "--source": true,
	"--version": true, "--who": true, "--workflow": true, "--worktree": true, "-h": true,
}

// shownOption is how an unknown option appears in an error. The value after
// "=" is never shown, and neither is a name that is not a known rig option:
// the argument may be a secret typed in the wrong place.
func shownOption(name string) string {
	if knownOptions[name] {
		return fmt.Sprintf("%q", name)
	}
	return "(not shown)"
}

// parse accepts `--name value`, `--name=value` and `--flag`, and returns the
// positionals. Anything else that starts with "-" is an error.
func (f *flagSet) parse(args []string) ([]string, error) {
	var pos []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !strings.HasPrefix(arg, "-") {
			pos = append(pos, arg)
			continue
		}
		name, val, hasVal := strings.Cut(arg, "=")
		if s, ok := f.strs[name]; ok {
			if !hasVal {
				if i+1 >= len(args) {
					return nil, fmt.Errorf("%s needs a value", name)
				}
				i++
				val = args[i]
			}
			*s = val
			f.given = append(f.given, name)
			continue
		}
		if b, ok := f.bools[name]; ok && !hasVal {
			*b = true
			continue
		}
		return nil, fmt.Errorf("unknown option %s", shownOption(name))
	}
	return pos, nil
}

// actorFlags registers --actor and --role (an alias) on fs, for a command that
// writes the store. Call the returned func after fs.parse succeeds: it checks
// the values and, when one was given, sets a.actorFlag so the store the command
// opens stamps its events with it. Empty, control-character or conflicting
// values are an error and leave a.actorFlag alone.
func (a *app) actorFlags(fs *flagSet) func() error {
	actor, role := fs.str("--actor"), fs.str("--role")
	seen := func(name string) bool {
		for _, n := range fs.given {
			if n == name {
				return true
			}
		}
		return false
	}
	return func() error {
		var vals []string
		for _, f := range []struct {
			name string
			v    *string
		}{{"--actor", actor}, {"--role", role}} {
			if !seen(f.name) {
				continue
			}
			v := strings.TrimSpace(*f.v)
			if v == "" {
				return errcode.Usagef("%s must not be empty", f.name)
			}
			if strings.IndexFunc(v, func(r rune) bool {
				return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r)
			}) >= 0 {
				return errcode.Usagef("%s must not contain control, format or line-separator characters", f.name)
			}
			vals = append(vals, v)
		}
		if len(vals) == 2 && vals[0] != vals[1] {
			return errcode.Usagef("--actor and --role are the same flag and disagree")
		}
		if len(vals) > 0 {
			a.actorFlag = vals[0]
		}
		return nil
	}
}
