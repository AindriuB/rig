package config

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/AindriuB/rig/internal/proc"
)

// gitTimeout bounds the one git call a local write makes.
const gitTimeout = 30 * time.Second

// ignoreLine is what a local write appends to the main checkout's .gitignore.
const ignoreLine = "/.rig/"

// Set writes key = value in scope, which is ScopeLocal, ScopeRepo or
// ScopeGlobal. It refuses credential-like keys, unknown keys and the
// global-only keys, and checks the value first. The write is atomic.
func (l *Layers) Set(scope, key, value string) error {
	if err := checkSettable(key); err != nil {
		return err
	}
	if err := checkScope(scope, key); err != nil {
		return err
	}
	if err := checkValue(key, value); err != nil {
		return err
	}
	if key == KeyTrackerProject {
		if err := checkProject(l.str(KeyTrackerKind), value); err != nil {
			return err
		}
	}
	return l.write(scope, key, value)
}

// Unset removes key from scope. Removing a key that is not set is not an
// error and writes nothing.
func (l *Layers) Unset(scope, key string) error {
	if err := checkSettable(key); err != nil {
		return err
	}
	if err := checkScope(scope, key); err != nil {
		return err
	}
	return l.write(scope, key, nil)
}

// write sets key to value in scope's file, or removes it when value is nil.
func (l *Layers) write(scope, key string, value any) error {
	var path string
	var name string // the repos section written, at repo scope
	var section func(raw map[string]any) map[string]any
	switch scope {
	case ScopeGlobal:
		path = l.globalPath
		section = func(raw map[string]any) map[string]any { return raw }
	case ScopeRepo:
		if l.repoKey == "" {
			if l.remoteErr != nil {
				return fmt.Errorf("no repo scope: %w", l.remoteErr)
			}
			return errors.New("no repo scope: the repository has no origin remote")
		}
		path = l.globalPath
		section = func(raw map[string]any) map[string]any {
			repos, ok := raw["repos"].(map[string]any)
			if !ok {
				repos = map[string]any{}
				raw["repos"] = repos
			}
			name, _ = matchSection(repos, l.repoKey)
			s, ok := repos[name].(map[string]any)
			if !ok {
				s = map[string]any{}
				repos[name] = s
			}
			return s
		}
	case ScopeLocal:
		if l.root == "" {
			return errors.New("no local scope outside a repository")
		}
		if err := l.checkLocalFiles(); err != nil {
			return err
		}
		path = l.localPath
		section = func(raw map[string]any) map[string]any { return raw }
	default:
		return fmt.Errorf("cannot write scope %q: use local, repo or global", scope)
	}

	raw, err := readRaw(path)
	if err != nil {
		return err
	}
	target := section(raw)
	changed := dropFlat(target, splitKey(key), false)
	changed = setNested(target, splitKey(key), value) || changed
	if scope == ScopeRepo {
		pruneRepos(raw, name)
	}
	if !changed {
		return nil
	}
	if scope == ScopeLocal {
		if err := l.makeLocalDir(); err != nil {
			return err
		}
	} else if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("config directory: %w", err)
	}
	data, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	if err := writeAtomic(path, append(data, '\n')); err != nil {
		return err
	}
	layer := l.layer(scope)
	if value == nil {
		delete(layer, key)
	} else {
		layer[key] = value
	}
	return nil
}

// setNested sets or, for a nil value, removes parts in m, pruning objects
// left empty. It reports whether m changed.
func setNested(m map[string]any, parts []string, value any) bool {
	if len(parts) == 1 {
		old, had := m[parts[0]]
		if value == nil {
			delete(m, parts[0])
			return had
		}
		m[parts[0]] = value
		s, ok := old.(string)
		return !had || !ok || s != value
	}
	sub, ok := m[parts[0]].(map[string]any)
	if !ok {
		if value == nil {
			return false
		}
		sub = map[string]any{}
		m[parts[0]] = sub
	}
	changed := setNested(sub, parts[1:], value)
	if len(sub) == 0 {
		delete(m, parts[0])
	}
	return changed
}

// dropFlat removes every spelling of parts in m that joins two or more of them
// into one name, such as "a.b", pruning objects it empties. joined says a name
// above m did. The nested spelling is setNested's. It reports whether m changed.
func dropFlat(m map[string]any, parts []string, joined bool) bool {
	changed := false
	for i := 1; i <= len(parts); i++ {
		head := strings.Join(parts[:i], ".")
		if i == len(parts) {
			if _, had := m[head]; had && (joined || i > 1) {
				delete(m, head)
				changed = true
			}
		} else if sub, ok := m[head].(map[string]any); ok && dropFlat(sub, parts[i:], joined || i > 1) {
			changed = true
			if len(sub) == 0 {
				delete(m, head)
			}
		}
	}
	return changed
}

// pruneRepos drops this repository's section, and repos itself, when empty.
// An empty section stays while another differs from it only in case, or that
// one's values would take effect.
func pruneRepos(raw map[string]any, key string) {
	repos, ok := raw["repos"].(map[string]any)
	if !ok {
		return
	}
	twin := func(k string) bool { return k != key && strings.EqualFold(k, key) }
	if s, ok := repos[key].(map[string]any); ok && len(s) == 0 && !slices.ContainsFunc(slices.Collect(maps.Keys(repos)), twin) {
		delete(repos, key)
	}
	if len(repos) == 0 {
		delete(raw, "repos")
	}
}

// writeAtomic writes data to a temporary file in path's directory and
// renames it into place, so a crash never leaves half a file.
func writeAtomic(path string, data []byte) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(f.Name())
		}
	}()
	if _, err = f.Write(data); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err = f.Sync(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err = f.Close(); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err = os.Chmod(f.Name(), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// makeLocalDir creates <root>/.rig. Only when it creates it, and nothing
// under .rig is tracked, it appends /.rig/ to <root>/.gitignore unless a
// line there already ignores it.
func (l *Layers) makeLocalDir() error { return MakeLocalDir(l.root) }

// MakeLocalDir creates <root>/.rig by the local-dir rule: when it creates the
// directory and nothing under it is tracked, /.rig/ is added to
// <root>/.gitignore unless a line there already ignores it.
func MakeLocalDir(root string) error {
	if err := checkLocalPaths(root); err != nil {
		return err
	}
	dir := filepath.Join(root, Dir)
	if _, err := os.Stat(dir); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	res, err := proc.Run(ctx, proc.Options{Dir: root}, "git", "ls-files", "-z", "--", Dir)
	if err != nil {
		return fmt.Errorf("git ls-files %s: %w", Dir, err)
	}
	tracked := len(bytes.TrimSpace(res.Stdout)) > 0
	if err := os.Mkdir(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	if tracked {
		return nil
	}
	return addIgnoreLine(filepath.Join(root, ".gitignore"))
}

// addIgnoreLine appends /.rig/ to the .gitignore at path, creating it, unless
// a line already ignores .rig.
func addIgnoreLine(path string) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		switch strings.TrimSpace(sc.Text()) {
		case "/.rig/", "/.rig", ".rig/", ".rig", "/.rig/*", ".rig/*", "**/.rig", "**/.rig/":
			return nil
		}
	}
	add := ignoreLine + "\n"
	if len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
		add = "\n" + add
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(add); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// checkLocalFiles refuses a local write when .rig is not a real directory, or
// .rig/config.json or .gitignore exists and is not a regular file. A
// repository can ship these as symlinks, and writing through one would reach
// outside the repository.
func (l *Layers) checkLocalFiles() error {
	if err := checkLocalPaths(l.root); err != nil {
		return err
	}
	return CheckLocalFile(l.root, ConfigFile)
}

// CheckLocalFile refuses a write to <root>/.rig/<rel> when .rig or .gitignore
// is a symlink or the wrong kind of file, when any existing directory between
// .rig and the file is not a real directory, or when the file exists and is
// not a regular file. A dangling link counts as existing.
func CheckLocalFile(root, rel string) error {
	if err := checkLocalPaths(root); err != nil {
		return err
	}
	parts := strings.Split(filepath.ToSlash(filepath.Clean(rel)), "/")
	p := filepath.Join(root, Dir)
	for i, part := range parts {
		p = filepath.Join(p, part)
		if err := checkRegular(p, i < len(parts)-1); err != nil {
			return err
		}
	}
	return nil
}

// checkLocalPaths refuses when <root>/.rig or <root>/.gitignore exists and is
// a symlink or the wrong kind of file.
func checkLocalPaths(root string) error {
	if err := checkRegular(filepath.Join(root, Dir), true); err != nil {
		return err
	}
	return checkRegular(filepath.Join(root, ".gitignore"), false)
}

func checkRegular(path string, wantDir bool) error {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if (wantDir && !fi.IsDir()) || (!wantDir && !fi.Mode().IsRegular()) {
		return fmt.Errorf("refusing to write: %s is not a regular %s", path,
			map[bool]string{true: "directory", false: "file"}[wantDir])
	}
	return nil
}
