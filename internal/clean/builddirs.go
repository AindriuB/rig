package clean

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/AindriuB/rig/internal/git"
)

// capture is the text a {n} or {slug} placeholder matched.
type capture struct{ kind, val string }

type segment struct {
	lit   string         // set when the segment has no placeholder or "*"
	re    *regexp.Regexp // otherwise
	kinds []string       // placeholder kind of each capture group
}

// compilePattern splits a relative pattern into segments. It returns nil for
// an absolute pattern or one with an empty, "." or ".." segment.
func compilePattern(p string) []segment {
	if p == "" || strings.HasPrefix(p, "/") || filepath.IsAbs(p) {
		return nil
	}
	var segs []segment
	for _, part := range strings.Split(filepath.ToSlash(p), "/") {
		if part == "" || part == "." || part == ".." {
			return nil
		}
		segs = append(segs, compileSegment(part))
	}
	return segs
}

func compileSegment(part string) segment {
	var b strings.Builder
	var kinds []string
	b.WriteString("^")
	rest := part
	for rest != "" {
		switch {
		case strings.HasPrefix(rest, "{n}"):
			b.WriteString(`(\d+)`)
			kinds = append(kinds, "n")
			rest = rest[3:]
		case strings.HasPrefix(rest, "{slug}"):
			b.WriteString(`([^/]+)`)
			kinds = append(kinds, "slug")
			rest = rest[6:]
		case rest[0] == '*':
			b.WriteString("[^/]*")
			rest = rest[1:]
		default:
			b.WriteString(regexp.QuoteMeta(rest[:1]))
			rest = rest[1:]
		}
	}
	b.WriteString("$")
	if len(kinds) == 0 && !strings.Contains(part, "*") {
		return segment{lit: part}
	}
	return segment{re: regexp.MustCompile(b.String()), kinds: kinds}
}

type found struct {
	rel  string // slash-separated, relative to the main checkout
	caps []capture
}

// matches lists the existing paths under root that match the pattern.
func matches(root string, segs []segment) []found {
	var out []found
	var walk func(dir, rel string, i int, caps []capture)
	walk = func(dir, rel string, i int, caps []capture) {
		last := i == len(segs)-1
		seg := segs[i]
		if seg.re == nil {
			next := filepath.Join(dir, seg.lit)
			fi, err := os.Lstat(next)
			if err != nil {
				return
			}
			nrel := path.Join(rel, seg.lit)
			if last {
				out = append(out, found{nrel, caps})
			} else if fi.IsDir() {
				walk(next, nrel, i+1, caps)
			}
			return
		}
		ents, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range ents {
			m := seg.re.FindStringSubmatch(e.Name())
			if m == nil {
				continue
			}
			nc := append([]capture(nil), caps...)
			for k, kind := range seg.kinds {
				nc = append(nc, capture{kind, m[k+1]})
			}
			nrel := path.Join(rel, e.Name())
			if last {
				out = append(out, found{nrel, nc})
			} else if e.IsDir() {
				walk(filepath.Join(dir, e.Name()), nrel, i+1, nc)
			}
		}
	}
	if len(segs) > 0 {
		walk(root, "", 0, nil)
	}
	return out
}

// liveKeys are what a live worktree answers to: its folder name, the last
// segment of its branch, and the leading digits of either.
type liveKeys struct{ keys, nums map[string]bool }

func keysOf(w git.Worktree) liveKeys {
	k := liveKeys{keys: map[string]bool{}, nums: map[string]bool{}}
	for _, key := range []string{filepath.Base(w.Path), path.Base(w.Branch)} {
		if key == "" || key == "." || key == "/" {
			continue
		}
		k.keys[key] = true
		if d := leadingDigits(key); d != "" {
			k.nums[d] = true
		}
	}
	return k
}

func leadingDigits(s string) string {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return s[:i]
}

// owners counts the live worktrees a folder belongs to.
func owners(f found, live []liveKeys) int {
	n := 0
	for _, k := range live {
		ok := true
		for _, c := range f.caps {
			if c.kind == "n" && !k.nums[c.val] || c.kind == "slug" && !k.keys[c.val] {
				ok = false
			}
		}
		if len(f.caps) == 0 && !k.keys[path.Base(f.rel)] {
			ok = false
		}
		if ok {
			n++
		}
	}
	return n
}

func (s *sweep) buildDirs() {
	if len(s.in.Opts.BuildDirs) == 0 {
		return
	}
	mainDir := s.wts[0].Path
	realMain := realPath(mainDir)
	var live []liveKeys
	var livePaths []string
	for _, w := range s.wts {
		if w.Bare || s.removed[pathKey(realPath(w.Path))] {
			continue
		}
		live = append(live, keysOf(w))
		livePaths = append(livePaths, realPath(w.Path))
	}
	seen := map[string]bool{}
	var all []found
	for _, p := range s.in.Opts.BuildDirs {
		for _, f := range matches(mainDir, compilePattern(p)) {
			if !seen[f.rel] {
				seen[f.rel] = true
				all = append(all, f)
			}
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].rel < all[j].rel })
	for _, f := range all {
		s.buildDir(f, mainDir, realMain, live, livePaths)
	}
}

func (s *sweep) buildDir(f found, mainDir, realMain string, live []liveKeys, livePaths []string) {
	it := Item{Kind: KindBuildDir, Path: f.rel}
	abs := filepath.Join(mainDir, filepath.FromSlash(f.rel))
	switch n := owners(f, live); {
	case n > 1:
		s.keep(it, "ambiguous", "")
		return
	case n == 1:
		s.keep(it, "owned", "")
		return
	}
	if fi, err := os.Lstat(abs); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		s.keep(it, "symlink", "")
		return
	}
	rp := realPath(abs)
	if pathKey(rp) == pathKey(realMain) || !within(rp, realMain) {
		s.keep(it, "outside-checkout", "")
		return
	}
	for _, lp := range livePaths {
		if within(lp, rp) {
			s.keep(it, "contains-worktree", "")
			return
		}
	}
	// An ignored folder can still hold force-added tracked files.
	if tracked, err := s.main.LsFiles(s.ctx, []string{":(literal)" + f.rel}); err != nil || len(tracked) > 0 {
		s.keep(it, "tracked", "")
		return
	}
	if ign, err := s.main.CheckIgnored(s.ctx, f.rel); err != nil || !ign {
		s.keep(it, "not-ignored", "")
		return
	}
	size, newest := dirStats(abs)
	if s.in.Opts.MinAge > 0 && s.in.Now().Sub(newest) < s.in.Opts.MinAge {
		s.keep(it, "recent", "")
		return
	}
	if r := s.openGuard(rp); r != "" {
		s.keep(it, r, "")
		return
	}
	if !s.in.Opts.NoSizes {
		it.Bytes = size
	}
	it.Action = ActionRemove
	if !s.apply {
		s.add(it)
		return
	}
	s.hook(it)
	if !safeToRemove(mainDir, realMain, f.rel, rp) {
		s.keep(it, "symlink", "the folder changed since listing")
		return
	}
	if err := os.RemoveAll(rp); err != nil {
		it.Action, it.Message = ActionFailed, err.Error()
	}
	s.add(it)
}

// safeToRemove re-checks, just before removal, that no component from the main
// checkout down is a symlink and that the folder still resolves to the listed
// real path inside the checkout.
func safeToRemove(mainDir, realMain, rel, listed string) bool {
	cur := mainDir
	for _, c := range strings.Split(rel, "/") {
		cur = filepath.Join(cur, c)
		if fi, err := os.Lstat(cur); err != nil || fi.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	resolved, err := filepath.EvalSymlinks(cur)
	return err == nil && pathKey(resolved) == pathKey(listed) && pathKey(resolved) != pathKey(realMain) && within(resolved, realMain)
}
