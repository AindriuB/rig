// Package trackersync holds the tracker push algorithm: it creates and links
// tracker issues for local tasks and resumes interrupted pushes.
package trackersync

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"

	"github.com/AindriuB/rig/internal/store"
)

// RepoName is the label-safe name of the repository's main directory:
// lowercased, other characters turned to "-", runs merged, trimmed, at most 24.
func RepoName(common string) string {
	dir := filepath.Dir(filepath.Clean(common))
	if filepath.Base(common) != ".git" { // a bare repository
		dir = strings.TrimSuffix(filepath.Base(common), ".git")
	} else {
		dir = filepath.Base(dir)
	}
	return LabelPart(dir, 24)
}

// LabelPart lowercases s, turns every other character into a hyphen, collapses
// hyphen runs and cuts the result to at most limit bytes.
func LabelPart(s string, limit int) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := b.String()
	for strings.Contains(out, "--") {
		out = strings.ReplaceAll(out, "--", "-")
	}
	out = strings.Trim(out, "-")
	if len(out) > limit {
		out = strings.TrimRight(out[:limit], "-")
	}
	return out
}

// Marker is the label that finds a task's issue again:
// rig/<repo>/<slug>-<h>, where <h> is the first 8 hex characters of the
// SHA-256 of the task's ULID, so two tasks never share a label. A long slug is
// shortened so the whole label stays within GitHub's 50-character limit.
func Marker(repo string, t store.Task) string {
	slug := t.Slug
	if slug == "" {
		slug = t.Short
	}
	sum := sha256.Sum256([]byte(t.ID))
	suffix := "-" + hex.EncodeToString(sum[:])[:8]
	prefix := "rig/" + repo + "/"
	keep := 50 - len(prefix) - len(suffix)
	if keep < 0 {
		keep = 0
	}
	if len(slug) > keep {
		slug = slug[:keep]
	}
	return prefix + strings.TrimRight(slug, "-") + suffix
}
