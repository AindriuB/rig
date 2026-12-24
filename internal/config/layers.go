package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Scopes a value can come from, highest precedence first.
const (
	ScopeLocal   = "local"    // <root>/.rig/config.json
	ScopeRepo    = "repo"     // the global file's repos."<repo key>" section
	ScopeRigJSON = "rig.json" // <root>/.claude/rig.json
	ScopeGlobal  = "global"   // the global file's top level
	ScopeDefault = "default"  // built in
)

// Dir is rig's config directory, below the home directory for the global
// file and below the main checkout's root for the local one; ConfigFile is
// the file in it.
const (
	Dir        = ".rig"
	ConfigFile = "config.json"
)

// Options say where the layers live.
type Options struct {
	// Home returns the user's home directory. Nil: os.UserHomeDir. "" with
	// no error means there is no global file: that layer is empty.
	Home func() (string, error)
	// Root is the main checkout's root; "" outside a repository.
	Root string
	// Remote is the origin remote's URL; "" when there is none.
	Remote string
}

// Value is one key's value and the scope it came from. Value is a string,
// or a []string for push.prefixes.
type Value struct {
	Key   string `json:"key"`
	Value any    `json:"value"`
	Scope string `json:"scope"`
}

// Tracker is the tracker in effect.
type Tracker struct {
	Kind    string
	URL     string
	Project string
}

// Layers is every config scope of one checkout, read once by Open.
type Layers struct {
	root       string
	repoKey    string // "" when the remote has none
	remoteErr  error  // why repoKey is "", if a remote was given
	section    string // the global file's repos section in use; "" when none
	globalPath string
	localPath  string

	local, repo, rigJSON, global map[string]any
	warnings                     []string
	urlBlocked                   error // why the local tracker.url was dropped, if it was
}

// Open reads ~/.rig/config.json (its top level and the repos section for
// this repository), <Root>/.rig/config.json and <Root>/.claude/rig.json.
// Missing files are empty layers. A bad key or value in any file is an
// error naming the file.
func Open(o Options) (*Layers, error) {
	homeFn := o.Home
	if homeFn == nil {
		homeFn = os.UserHomeDir
	}
	home, err := homeFn()
	if err != nil {
		return nil, fmt.Errorf("home directory: %w", err)
	}
	l := &Layers{
		root:       o.Root,
		globalPath: "",
		local:      map[string]any{},
		repo:       map[string]any{},
		rigJSON:    map[string]any{},
		global:     map[string]any{},
	}
	if o.Remote != "" {
		l.repoKey, l.remoteErr = RepoKey(o.Remote)
	}

	if home != "" {
		l.globalPath = filepath.Join(home, Dir, ConfigFile)
		raw, err := readRaw(l.globalPath)
		if err != nil {
			return nil, err
		}
		repos, err := reposOf(l.globalPath, raw)
		if err != nil {
			return nil, err
		}
		// A section under the name rig used for an unclear address must not be
		// skipped in silence: it may narrow push.prefixes.
		if l.RemoteUnclear() {
			old, _ := splitRemote(strings.TrimSpace(o.Remote))
			for name := range repos {
				if old != "" && strings.EqualFold(name, old) {
					return nil, fmt.Errorf("%s: a section of repos is named after origin's address, which is unclear "+
						"and may hold a password or token, so neither is shown; "+
						"correct the address of origin or delete that section", l.globalPath)
				}
			}
		}
		delete(raw, "repos")
		var twice []string
		if l.global, _, twice, err = flattenFile(l.globalPath, raw, nil); err != nil {
			return nil, err
		}
		l.warnTwice(l.globalPath, twice)
		name, alike := matchSection(repos, l.repoKey)
		if len(alike) > 1 {
			l.warnings = append(l.warnings, fmt.Sprintf(
				"%s: repos has sections %s that differ only in case; %q is used",
				l.globalPath, quoteAll(alike), name))
		}
		if section, ok := repos[name]; ok && l.repoKey != "" {
			l.section = name
			where := fmt.Sprintf("%s repos[%q]", l.globalPath, name)
			var twice []string
			if l.repo, _, twice, err = flattenFile(where, section, nil); err != nil {
				return nil, err
			}
			l.warnTwice(where, twice)
		}
	}

	if o.Root != "" {
		l.localPath = filepath.Join(o.Root, Dir, ConfigFile)
		raw, err := readRaw(l.localPath)
		if err != nil {
			return nil, err
		}
		var ignored, twice []string
		if l.local, ignored, twice, err = flattenFile(l.localPath, raw, globalOnly); err != nil {
			return nil, err
		}
		l.warnTwice(l.localPath, twice)
		for _, k := range ignored {
			l.warnings = append(l.warnings, fmt.Sprintf(
				"%s: %s is read only from the global file; ignored here", l.localPath, k))
		}
		l.vetLocalURL()
		c, err := read(o.Root)
		if err != nil {
			return nil, err
		}
		if c.Forge != "" {
			l.rigJSON[KeyForgeKind] = c.Forge
		}
		if c.Host != "" {
			if err := checkValue(KeyForgeHost, c.Host); err != nil {
				return nil, fmt.Errorf("%s: %w", filepath.Join(o.Root, File), err)
			}
			l.rigJSON[KeyForgeHost] = c.Host
		}
		if len(c.PushPrefixes) > 0 {
			l.rigJSON[KeyPushPrefixes] = c.PushPrefixes
		}
	}
	return l, nil
}

func (l *Layers) warnTwice(where string, keys []string) {
	for _, k := range keys {
		l.warnings = append(l.warnings, fmt.Sprintf(
			"%s: %s is written more than once; a nested value wins over a flat one", where, k))
	}
}

// matchSection returns the name of the section for key: key itself when there
// is one, else the first in byte order that differs from it only in case, else
// key. alike lists every such name when there was no exact one.
func matchSection[T any](repos map[string]T, key string) (name string, alike []string) {
	if _, ok := repos[key]; ok || key == "" {
		return key, nil
	}
	for k := range repos {
		if strings.EqualFold(k, key) {
			alike = append(alike, k)
		}
	}
	if len(alike) == 0 {
		return key, nil
	}
	slices.Sort(alike)
	return alike[0], alike
}

func quoteAll(names []string) string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = fmt.Sprintf("%q", n)
	}
	return strings.Join(quoted, ", ")
}

// RepoKey is this repository's key in the global file, "" if it has none.
func (l *Layers) RepoKey() string { return l.repoKey }

// RepoSection is the name of the global file's repos section in use for this
// repository, false when the file has none.
func (l *Layers) RepoSection() (string, bool) { return l.section, l.section != "" }

// RemoteUnclear reports that the origin remote may hold a secret where its
// host or path should be, so nothing may be taken from it.
func (l *Layers) RemoteUnclear() bool { return errors.Is(l.remoteErr, errRemoteUnclear) }

// order is where key is looked up, highest precedence first.
func order(key string) []string {
	switch key {
	case KeyPushPrefixes:
		// rig.json's pushPrefixes wins when present; a project .rig file
		// never sets it.
		return []string{ScopeRigJSON, ScopeRepo, ScopeGlobal, ScopeDefault}
	case KeyUpdateAuto:
		// Read from the global file alone, as UpdateAuto does.
		return []string{ScopeGlobal, ScopeDefault}
	case KeyWorkflow, KeyTrackerCommand, KeyCleanBuildDirs, KeyCleanDisposable:
		return []string{ScopeRepo, ScopeGlobal, ScopeDefault}
	}
	return []string{ScopeLocal, ScopeRepo, ScopeRigJSON, ScopeGlobal, ScopeDefault}
}

// Order returns the scopes key is looked up in, highest precedence first: the
// order Get uses.
func Order(key string) []string { return order(key) }

func (l *Layers) layer(scope string) map[string]any {
	switch scope {
	case ScopeLocal:
		return l.local
	case ScopeRepo:
		return l.repo
	case ScopeRigJSON:
		return l.rigJSON
	case ScopeGlobal:
		return l.global
	}
	return defaults
}

var defaults = map[string]any{
	KeyTrackerKind:  TrackerLocal,
	KeyWorkflow:     DefaultWorkflow,
	KeyPushPrefixes: DefaultPushPrefixes,
	KeyUpdateAuto:   UpdateAutoOff,
}

// Get returns the value of key in effect and its scope. It is false for a
// key that is not set anywhere and has no default, or that is not a key.
func (l *Layers) Get(key string) (Value, bool) {
	if !slices.Contains(keys, key) {
		return Value{}, false
	}
	for _, scope := range order(key) {
		if v, ok := l.layer(scope)[key]; ok {
			return Value{Key: key, Value: clone(v), Scope: scope}, true
		}
	}
	return Value{}, false
}

// GetIn returns key's value in one scope only.
func (l *Layers) GetIn(scope, key string) (Value, bool) {
	if !slices.Contains(keys, key) || !slices.Contains(order(key), scope) {
		return Value{}, false
	}
	v, ok := l.layer(scope)[key]
	if !ok {
		return Value{}, false
	}
	return Value{Key: key, Value: clone(v), Scope: scope}, true
}

// List returns every key in effect, sorted by key.
func (l *Layers) List() []Value {
	var out []Value
	for _, k := range keys {
		if v, ok := l.Get(k); ok {
			out = append(out, v)
		}
	}
	return out
}

// Warnings returns what is wrong but not fatal: repos sections that differ only
// in case, a key written more than once, keys a project file may not set, a
// local tracker.url that is dropped, a tracker.kind that turns nothing on, and
// a tracker that a command needing it would refuse.
func (l *Layers) Warnings() []string {
	out := slices.Clone(l.warnings)
	if _, inert := l.TrackerKind(); inert.Kind != "" {
		out = append(out, TrackerHint(inert))
	}
	if _, err := l.Tracker(); err != nil {
		out = append(out, err.Error())
	}
	return out
}

// InertKind is a non-local tracker.kind that turns nothing on, and the scope
// it was found in: global or rig.json. The zero value means there is none.
type InertKind struct{ Kind, Scope string }

// TrackerKind is the one rule for which tracker kind is in effect: the kind
// from local or repo scope, else local. A tracker.kind set only at the global
// top level or in rig.json turns nothing on (rig.json is committed, so a
// cloned repository must not turn its own tracker on); it is returned as inert
// so a caller can say so. The higher scope, rig.json, is the one reported. Get
// and GetIn still report the file's value.
func (l *Layers) TrackerKind() (kind Value, inert InertKind) {
	for _, scope := range []string{ScopeLocal, ScopeRepo} {
		if v, ok := l.GetIn(scope, KeyTrackerKind); ok {
			return v, InertKind{}
		}
	}
	for _, scope := range []string{ScopeRigJSON, ScopeGlobal} {
		if v, ok := l.GetIn(scope, KeyTrackerKind); ok {
			if s, _ := v.Value.(string); s != "" && s != TrackerLocal {
				inert = InertKind{Kind: s, Scope: scope}
				break
			}
		}
	}
	return Value{Key: KeyTrackerKind, Value: TrackerLocal, Scope: ScopeDefault}, inert
}

// TrackerHint is the line that says an inert tracker.kind turns nothing on and
// how to turn the tracker on for one repository.
func TrackerHint(in InertKind) string {
	where := "the global config"
	if in.Scope == ScopeRigJSON {
		where = ".claude/rig.json"
	}
	return fmt.Sprintf("tracker.kind %q in %s does not turn on a tracker; "+
		"turn it on for this repository with: rig config set tracker.kind %s --repo", in.Kind, where, in.Kind)
}

func (l *Layers) str(key string) string {
	v, _ := l.Get(key)
	s, _ := v.Value.(string)
	return s
}

// Tracker returns the tracker in effect, or an error naming the key it is
// missing: jira needs tracker.url and tracker.project.
func (l *Layers) Tracker() (Tracker, error) {
	kv, _ := l.TrackerKind()
	kind, _ := kv.Value.(string)
	t := Tracker{Kind: kind, URL: l.str(KeyTrackerURL), Project: l.str(KeyTrackerProject)}
	if t.Kind == TrackerJira {
		if t.URL == "" {
			return t, fmt.Errorf("tracker.kind is %q but %s is not set", t.Kind, KeyTrackerURL)
		}
		if t.Project == "" {
			return t, fmt.Errorf("tracker.kind is %q but %s is not set", t.Kind, KeyTrackerProject)
		}
	}
	if t.Project != "" {
		if err := checkProject(t.Kind, t.Project); err != nil {
			return t, err
		}
	}
	return t, nil
}

func clone(v any) any {
	if s, ok := v.([]string); ok {
		return slices.Clone(s)
	}
	return v
}

// readRaw reads a JSON object file. A missing file is an empty object.
func readRaw(path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, err
	}
	var raw map[string]any
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&raw); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if raw == nil {
		raw = map[string]any{}
	}
	return raw, nil
}

// reposOf returns the global file's repos sections.
func reposOf(path string, raw map[string]any) (map[string]map[string]any, error) {
	out := map[string]map[string]any{}
	r, ok := raw["repos"]
	if !ok {
		return out, nil
	}
	m, ok := r.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: repos must be an object", path)
	}
	for k, v := range m {
		section, ok := v.(map[string]any)
		if !ok {
			if strings.ContainsAny(k, "@?") {
				return nil, fmt.Errorf("%s: a section of repos, not named here as it may hold a password or token, must be an object", path)
			}
			return nil, fmt.Errorf("%s: repos[%q] must be an object", path, k)
		}
		out[k] = section
	}
	return out, nil
}

// flattenFile turns nested objects into dotted keys and checks each key and
// value. Keys in ignore are dropped unchecked and returned, sorted. A key
// written both nested and flat ("a.b") takes the nested value and is returned
// in twice, sorted.
func flattenFile(where string, raw map[string]any, ignore []string) (out map[string]any, ignored, twice []string, err error) {
	out = map[string]any{}
	var walk func(prefix string, flat bool, m map[string]any) error
	walk = func(prefix string, flat bool, m map[string]any) error {
		// Sorted, so which of two flat spellings wins does not change by run.
		for _, k := range slices.Sorted(maps.Keys(m)) {
			v := m[k]
			flat := flat || strings.Contains(k, ".")
			key := k
			if prefix != "" {
				key = prefix + "." + k
			}
			if slices.Contains(ignore, key) {
				ignored = append(ignored, key)
				continue
			}
			if sub, ok := v.(map[string]any); ok {
				if err := walk(key, flat, sub); err != nil {
					return err
				}
				continue
			}
			if err := checkKey(key); err != nil {
				return fmt.Errorf("%s: %w", where, err)
			}
			val, err := parseValue(key, v)
			if err != nil {
				return fmt.Errorf("%s: %w", where, err)
			}
			if _, seen := out[key]; seen {
				twice = append(twice, key)
				if flat {
					continue
				}
			}
			out[key] = val
		}
		return nil
	}
	if err := walk("", false, raw); err != nil {
		return nil, nil, nil, err
	}
	slices.Sort(ignored)
	slices.Sort(twice)
	return out, ignored, slices.Compact(twice), nil
}

// splitKey splits a dotted key into its nested object path.
func splitKey(key string) []string { return strings.Split(key, ".") }
