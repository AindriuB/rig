package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/AindriuB/rig/internal/config"
	"github.com/AindriuB/rig/internal/workflow"
)

// templateBlurbs is the one line `rig init` prints for each template.
var templateBlurbs = map[string]string{
	"minimal":  "open, done, dropped",
	"pr-gated": "planned, implementing, pr_open, merged, with a pull request and a recorded sha",
	"kit-loop": "intake, review, verify and merge, with findings and gates",
}

func templateList() string {
	var b strings.Builder
	for _, n := range workflow.Templates() {
		fmt.Fprintf(&b, "  %-9s %s\n", n, templateBlurbs[n])
	}
	return b.String()
}

// initCmd implements `rig init --template <name>`: it writes a starter
// workflow file, validates it and prints the next steps.
//
// Exit 0: written. Exit 1: the file exists and --force was not given. Exit 2:
// usage, or an error; a file that failed validation is removed again.
func (a *app) initCmd(ctx context.Context, args []string) int {
	const cmd = "init"
	fs := newFlags()
	tmpl, out := fs.str("--template"), fs.str("--out")
	force, asJSON := fs.boolean("--force"), fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	if len(pos) > 0 {
		return a.failUsage(cmd, "unexpected argument %q", pos[0])
	}
	data, ok := workflow.Template(*tmpl)
	if !ok {
		if *tmpl == "" {
			return a.failUsage(cmd, "--template is required; templates are:\n%s", templateList())
		}
		return a.failUsage(cmd, "no template %q; templates are:\n%s", *tmpl, templateList())
	}

	path, localRoot, rel := *out, "", ""
	if path == "" {
		main, err := a.mainCheckout(ctx, "")
		if err != nil {
			return a.fail(cmd, "%v (use --out outside a repository)", err)
		}
		localRoot, rel = main.Dir, "workflow.json"
		path = filepath.Join(main.Dir, config.Dir, rel)
	} else {
		cwd := a.cwd
		if r, err := filepath.EvalSymlinks(cwd); err == nil {
			cwd = r
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		path = filepath.Clean(path)
		if main, err := a.mainCheckout(ctx, ""); err == nil {
			if r, ok := underLocalDir(main.Dir, path); ok {
				if r == "" {
					return a.failUsage(cmd, "--out %s is the %s directory itself; name a file in it", path, config.Dir)
				}
				localRoot, rel = main.Dir, r
			}
		}
	}

	if localRoot != "" {
		if err := config.CheckLocalFile(localRoot, rel); err != nil {
			return a.fail(cmd, "%v", err)
		}
	}
	if _, err := os.Lstat(path); err == nil && !*force {
		_, _ = fmt.Fprintf(a.stderr, "rig init: %s exists; use --force to replace it\n", path)
		return 1
	}
	if localRoot != "" {
		if err := config.MakeLocalDir(localRoot); err != nil {
			return a.fail(cmd, "%v", err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return a.fail(cmd, "%v", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return a.fail(cmd, "%v", err)
	}
	if _, _, err := workflow.Load(path); err != nil {
		_ = os.Remove(path)
		var invalid *workflow.InvalidError
		if errors.As(err, &invalid) {
			return a.fail(cmd, "template %s is invalid: %v", *tmpl, err)
		}
		return a.fail(cmd, "%v", err)
	}

	encPath, err := json.Marshal(path)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	hint := "add \"workflow\": " + string(encPath) + " to ~/.rig/config.json by hand; it applies to all repositories"
	remote, key := a.originKey(ctx)
	if section, ok := a.repoSection(remote); ok {
		// Another spelling of the name would hide the section's other keys.
		encSection, err := json.Marshal(section)
		if err != nil {
			return a.fail(cmd, "%v", err)
		}
		hint = "set \"workflow\": " + string(encPath) + " by hand in the section " + string(encSection) + " that \"repos\" in ~/.rig/config.json already has"
	} else if key != "" {
		encKey, err := json.Marshal(key)
		if err != nil {
			return a.fail(cmd, "%v", err)
		}
		hint = "add \"repos\": {" + string(encKey) + ": {\"workflow\": " + string(encPath) + "}} to ~/.rig/config.json by hand, merging the entry into any existing \"repos\" object instead of adding a second \"repos\" key"
	}
	next := []string{
		hint,
		"rig workflow show",
		"rig task new --slug <s> --title <t>",
	}
	if *asJSON {
		b, err := json.Marshal(struct {
			Template string   `json:"template"`
			Path     string   `json:"path"`
			Next     []string `json:"next"`
		}{*tmpl, path, next})
		if err != nil {
			return a.fail(cmd, "%v", err)
		}
		_, _ = fmt.Fprintln(a.stdout, string(b))
		return 0
	}
	_, _ = fmt.Fprintf(a.stdout, "wrote %s (template %s)\n\nNext steps:\n", path, *tmpl)
	for _, n := range next {
		_, _ = fmt.Fprintf(a.stdout, "  %s\n", n)
	}
	return 0
}

// originKey is the current repository's origin and its repo key, both "" when
// there is no repository, no origin or the origin has no key.
func (a *app) originKey(ctx context.Context) (remote, key string) {
	main, err := a.mainCheckout(ctx, "")
	if err != nil {
		return "", ""
	}
	remote, err = main.RemoteURL(ctx, "origin")
	if err != nil {
		return "", ""
	}
	key, err = config.RepoKey(remote)
	if err != nil {
		return "", ""
	}
	return remote, key
}

// repoSection is the global file's repos section in use for remote, false when
// there is none or the file cannot be read as config.
func (a *app) repoSection(remote string) (string, bool) {
	layers, err := config.Open(config.Options{Home: a.homeDir, Remote: remote})
	if err != nil {
		return "", false
	}
	return layers.RepoSection()
}

// underLocalDir reports path relative to <root>/.rig when path lies under it,
// or "" when path is <root>/.rig itself.
// It never resolves the leaf: it walks up the existing parent directories of
// path and takes the first one that is the same directory as root (os.SameFile),
// so another spelling of the repo (a symlinked parent, a different case) is
// still recognised. The first part of the remainder is .rig when it is the same
// directory as <root>/.rig, or, while that does not exist, when it is named
// .rig (in any case where the filesystem folds case).
func underLocalDir(root, path string) (string, bool) {
	rootInfo, err := os.Stat(root)
	if err != nil {
		return "", false
	}
	for p := filepath.Dir(path); ; p = filepath.Dir(p) {
		if info, err := os.Stat(p); err == nil && os.SameFile(info, rootInfo) {
			r, err := filepath.Rel(p, path)
			if err != nil {
				return "", false
			}
			parts := strings.Split(r, string(filepath.Separator))
			if !isLocalDirName(root, p, parts[0]) {
				return "", false
			}
			if len(parts) == 1 {
				return "", true // <root>/.rig itself
			}
			return filepath.Join(parts[1:]...), true
		}
		if filepath.Dir(p) == p {
			return "", false
		}
	}
}

// isLocalDirName reports whether <parent>/<name> is <root>/.rig.
func isLocalDirName(root, parent, name string) bool {
	if rigInfo, err := os.Stat(filepath.Join(root, config.Dir)); err == nil {
		got, err := os.Stat(filepath.Join(parent, name))
		return err == nil && os.SameFile(got, rigInfo)
	}
	if name == config.Dir {
		return true
	}
	// .rig does not exist yet: a differently cased name is the same name only
	// where the filesystem folds case, which .git (always present) shows.
	if !strings.EqualFold(name, config.Dir) {
		return false
	}
	lower, err1 := os.Stat(filepath.Join(root, ".git"))
	upper, err2 := os.Stat(filepath.Join(root, ".GIT"))
	return err1 == nil && err2 == nil && os.SameFile(lower, upper)
}
