package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/AindriuB/rig/internal/proc"
)

// ErrRefMoved reports that UpdateRef found the ref somewhere other than the
// expected old value, so another writer got there first.
var ErrRefMoved = errors.New("ref moved")

// plumbingEnv is the fixed identity commit-tree records. It does not depend on
// the user's git configuration.
var plumbingEnv = []string{
	"GIT_AUTHOR_NAME=rig", "GIT_AUTHOR_EMAIL=rig@localhost",
	"GIT_COMMITTER_NAME=rig", "GIT_COMMITTER_EMAIL=rig@localhost",
}

// runIn is run with data on stdin and extra environment.
func (r Repo) runIn(ctx context.Context, stdin []byte, extraEnv []string, args ...string) (proc.Result, error) {
	return r.runOpts(ctx, proc.Options{}, stdin, extraEnv, args...)
}

// runOpts is runIn starting from the given options.
func (r Repo) runOpts(ctx context.Context, o proc.Options, stdin []byte, extraEnv []string, args ...string) (proc.Result, error) {
	full := args
	if r.Dir != "" {
		full = append([]string{"-C", r.Dir}, args...)
	}
	o.Env = append(append([]string{}, env...), extraEnv...)
	o.Timeout, o.Stdin = queryTimeout, bytes.NewReader(stdin)
	return proc.Run(ctx, o, "git", full...)
}

func (r Repo) outIn(ctx context.Context, stdin []byte, extraEnv []string, args ...string) (string, error) {
	res, err := r.runIn(ctx, stdin, extraEnv, args...)
	if err != nil {
		return "", wrap(args, res, err)
	}
	return strings.TrimSpace(string(res.Stdout)), nil
}

// WriteBlob stores data as a loose blob and returns its object id.
func (r Repo) WriteBlob(ctx context.Context, data []byte) (string, error) {
	return r.outIn(ctx, data, nil, "hash-object", "-w", "--stdin")
}

// TreeEntry is one line of a tree: Mode like "100644", Type "blob" or "tree".
type TreeEntry struct {
	Mode string
	Type string
	OID  string
	Name string
}

// MakeTree writes a tree of the given entries and returns its object id.
func (r Repo) MakeTree(ctx context.Context, entries []TreeEntry) (string, error) {
	var b strings.Builder
	for _, e := range entries {
		if e.Name == "" || strings.ContainsAny(e.Name, "\n\x00") {
			return "", fmt.Errorf("git mktree: invalid entry name %q", e.Name)
		}
		fmt.Fprintf(&b, "%s %s %s\t%s\n", e.Mode, e.Type, e.OID, e.Name)
	}
	return r.outIn(ctx, []byte(b.String()), nil, "mktree")
}

// CommitTree creates a commit of tree with the given parents and message,
// authored and committed as rig <rig@localhost>. It moves no ref.
func (r Repo) CommitTree(ctx context.Context, tree string, parents []string, message string) (string, error) {
	args := []string{"commit-tree", "--no-gpg-sign", tree}
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	args = append(args, "-F", "-")
	return r.outIn(ctx, []byte(message), plumbingEnv, args...)
}

// UpdateRef points ref at newOID if it is currently at oldOID. An empty oldOID
// means the ref must not exist. If the ref is elsewhere it returns ErrRefMoved.
func (r Repo) UpdateRef(ctx context.Context, ref, newOID, oldOID string) error {
	args := []string{"update-ref", ref, newOID, oldOID}
	res, err := r.run(ctx, queryTimeout, args...)
	if err == nil {
		return nil
	}
	var ee *proc.ExitError
	if errors.As(err, &ee) {
		cur, ok, rerr := r.ResolveRef(ctx, ref)
		if rerr == nil && (ok != (oldOID != "") || (ok && cur != oldOID)) {
			return ErrRefMoved
		}
	}
	return wrap(args, res, err)
}

// DeleteBranchAt deletes refs/heads/<branch> only if it is still at tip, with
// update-ref -d. A branch that moved or is gone returns ErrRefMoved.
func (r Repo) DeleteBranchAt(ctx context.Context, branch, tip string) error {
	if branch == "" || strings.HasPrefix(branch, "-") || tip == "" {
		return fmt.Errorf("git update-ref: invalid branch %q or tip", branch)
	}
	ref := "refs/heads/" + branch
	args := []string{"update-ref", "-d", ref, tip}
	res, err := r.run(ctx, queryTimeout, args...)
	if err == nil {
		return nil
	}
	var ee *proc.ExitError
	if errors.As(err, &ee) {
		cur, ok, rerr := r.ResolveRef(ctx, ref)
		if rerr == nil && (!ok || cur != tip) {
			return ErrRefMoved
		}
	}
	return wrap(args, res, err)
}

// ResolveRef returns the object id ref points at; ok is false if it does not
// exist.
func (r Repo) ResolveRef(ctx context.Context, ref string) (oid string, ok bool, err error) {
	args := []string{"rev-parse", "-q", "--verify", ref}
	res, err := r.run(ctx, queryTimeout, args...)
	var ee *proc.ExitError
	if errors.As(err, &ee) && ee.Code == 1 {
		return "", false, nil
	}
	if err != nil {
		return "", false, wrap(args, res, err)
	}
	return strings.TrimSpace(string(res.Stdout)), true, nil
}

// ResolveRefs is ResolveRef for many refs, with one git cat-file process. The
// result holds the refs that exist. A name with a line break is not asked for.
func (r Repo) ResolveRefs(ctx context.Context, refs []string) (map[string]string, error) {
	var asked []string
	var in strings.Builder
	for _, ref := range refs {
		if strings.ContainsRune(ref, 0) {
			return nil, fmt.Errorf("git cat-file: invalid ref %q", ref)
		}
		if !strings.ContainsAny(ref, "\r\n") {
			asked = append(asked, ref)
			in.WriteString(ref + "\n")
		}
	}
	if len(asked) == 0 {
		return nil, nil
	}
	args := []string{"cat-file", "--batch-check"}
	res, err := r.runOpts(ctx, proc.Options{AllStdout: true}, []byte(in.String()), nil, args...)
	if err != nil {
		return nil, wrap(args, res, err)
	}
	lines := strings.Split(strings.TrimSuffix(string(res.Stdout), "\n"), "\n")
	if len(lines) != len(asked) {
		return nil, fmt.Errorf("git cat-file: %d answers for %d refs", len(lines), len(asked))
	}
	oids := map[string]string{}
	for i, line := range lines {
		// A name may hold spaces, so this is checked before splitting.
		if line == asked[i]+" missing" {
			continue
		}
		f := strings.Fields(line)
		if len(f) != 3 {
			return nil, fmt.Errorf("git cat-file: %q: unexpected answer %q", asked[i], line)
		}
		if _, err := strconv.Atoi(f[2]); err != nil {
			return nil, fmt.Errorf("git cat-file: %q: unexpected answer %q", asked[i], line)
		}
		oids[asked[i]] = f[0]
	}
	return oids, nil
}

// Ref is a ref name and the object id it points at.
type Ref struct {
	Name string
	OID  string
}

// ReadRefs lists every ref under prefix, for example "refs/rig/tasks/".
func (r Repo) ReadRefs(ctx context.Context, prefix string) ([]Ref, error) {
	out, err := r.out(ctx, "for-each-ref", "--format=%(objectname) %(refname)", prefix)
	if err != nil || out == "" {
		return nil, err
	}
	var refs []Ref
	for _, line := range strings.Split(out, "\n") {
		oid, name, ok := strings.Cut(line, " ")
		if !ok {
			return nil, fmt.Errorf("git for-each-ref: unexpected line %q", line)
		}
		refs = append(refs, Ref{Name: name, OID: oid})
	}
	return refs, nil
}

// Blob is the result of one ReadBlobs spec.
type Blob struct {
	Spec    string
	Data    []byte
	Missing bool
	Err     error // git's error for a corrupt object; Missing is then set too
}

// maxCorrupt is how many corrupt objects one ReadBlobs call reads past. More
// than that and the object store is taken to be unreadable.
const maxCorrupt = 16

// ReadBlobs reads every spec (for example "refs/rig/tasks/X:log.jsonl") with
// one git cat-file --batch process. Results are in the order of specs. git
// stops at a corrupt object, so that spec is reported Missing with its error
// and the specs after it are read by another process.
func (r Repo) ReadBlobs(ctx context.Context, specs []string) ([]Blob, error) {
	if len(specs) == 0 {
		return nil, nil
	}
	for _, s := range specs {
		if s == "" || strings.ContainsAny(s, "\n\x00") {
			return nil, fmt.Errorf("git cat-file: invalid spec %q", s)
		}
	}
	args := []string{"cat-file", "--batch"}
	blobs := make([]Blob, 0, len(specs))
	for corrupt := 0; len(blobs) < len(specs); corrupt++ {
		left := specs[len(blobs):]
		// The store needs every log whole, so the output cap does not apply.
		res, err := r.runOpts(ctx, proc.Options{AllStdout: true}, []byte(strings.Join(left, "\n")+"\n"), nil, args...)
		if err != nil && !corruptObject(res, err) {
			return nil, wrap(args, res, err)
		}
		read, perr := parseBatch(res.Stdout, left)
		blobs = append(blobs, read...)
		if err == nil {
			if perr != nil {
				return nil, perr
			}
			break
		}
		if len(read) == len(left) || corrupt == maxCorrupt {
			return nil, wrap(args, res, err)
		}
		blobs = append(blobs, Blob{Spec: left[len(read)], Missing: true, Err: wrap(args, res, err)})
	}
	return blobs, nil
}

// corruptObject reports whether cat-file stopped because an object is corrupt.
// A message rig does not know is not one.
func corruptObject(res proc.Result, err error) bool {
	var ee *proc.ExitError
	if !errors.As(err, &ee) || ee.Code != 128 {
		return false
	}
	msg := lastLine(res.Stderr)
	return strings.HasSuffix(msg, " is corrupt") || strings.HasPrefix(msg, "fatal: unable to stream ")
}

// parseBatch decodes the output of cat-file --batch. It returns the results
// that are complete, and an error if they do not cover every spec.
func parseBatch(rest []byte, specs []string) ([]Blob, error) {
	blobs := make([]Blob, 0, len(specs))
	for _, spec := range specs {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			return blobs, fmt.Errorf("git cat-file: output ended before %q", spec)
		}
		header := string(rest[:i])
		rest = rest[i+1:]
		if strings.HasSuffix(header, " missing") {
			blobs = append(blobs, Blob{Spec: spec, Missing: true})
			continue
		}
		f := strings.Fields(header)
		if len(f) != 3 {
			return blobs, fmt.Errorf("git cat-file: %q: unexpected header %q", spec, header)
		}
		size, err := strconv.Atoi(f[2])
		if err != nil || size < 0 || len(rest) < size+1 || rest[size] != '\n' {
			return blobs, fmt.Errorf("git cat-file: %q: bad header or short output %q", spec, header)
		}
		blobs = append(blobs, Blob{Spec: spec, Data: append([]byte{}, rest[:size]...)})
		rest = rest[size+1:]
	}
	return blobs, nil
}
