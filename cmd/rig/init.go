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
		return a.fail(cmd, "unexpected argument %q", pos[0])
	}
	data, ok := workflow.Template(*tmpl)
	if !ok {
		if *tmpl == "" {
			return a.fail(cmd, "--template is required; templates are:\n%s", templateList())
		}
		return a.fail(cmd, "no template %q; templates are:\n%s", *tmpl, templateList())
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
			roots := []string{main.Dir}
			if r, err := filepath.EvalSymlinks(main.Dir); err == nil {
				roots = append(roots, r)
			}
			for _, root := range roots {
				if r, ok := underLocalDir(root, path); ok {
					localRoot, rel = main.Dir, r
					break
				}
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

	next := []string{
		"rig config set workflow " + path + " --global",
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

// underLocalDir reports path relative to <root>/.rig when path lies under it.
func underLocalDir(root, path string) (string, bool) {
	r, err := filepath.Rel(filepath.Join(root, config.Dir), path)
	if err != nil || r == "." || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", false
	}
	return r, true
}
