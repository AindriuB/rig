//go:build !windows

package proc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// script writes an executable shell script at dir/rel that echoes out.
func script(t *testing.T, dir, rel, out string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\necho "+out+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestAuditC1RelativeProgramStartsFromDir(t *testing.T) {
	rigDir, dir := t.TempDir(), t.TempDir()
	script(t, rigDir, "scripts/h.sh", "rig")
	script(t, dir, "scripts/h.sh", "dir")
	t.Chdir(rigDir)
	res, err := Run(context.Background(), Options{Dir: dir}, "./scripts/h.sh")
	if err != nil || string(res.Stdout) != "dir\n" {
		t.Fatalf("got %q, %v", res.Stdout, err)
	}
}

func TestAuditC1RelativeProgramWithRelativeDir(t *testing.T) {
	rigDir := t.TempDir()
	script(t, rigDir, "sub/h.sh", "sub")
	t.Chdir(rigDir)
	res, err := Run(context.Background(), Options{Dir: "sub"}, "./h.sh")
	if err != nil || string(res.Stdout) != "sub\n" {
		t.Fatalf("got %q, %v", res.Stdout, err)
	}
}

func TestAuditC1ProgramOnlyInRigFolderIsNotFound(t *testing.T) {
	rigDir := t.TempDir()
	script(t, rigDir, "scripts/h.sh", "rig")
	t.Chdir(rigDir)
	_, err := Run(context.Background(), Options{Dir: t.TempDir()}, "./scripts/h.sh")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestAuditC1DotDotAfterSymlinkedDir(t *testing.T) {
	root := t.TempDir()
	script(t, root, "a/h.sh", "real")
	script(t, root, "h.sh", "lexical")
	if err := os.Mkdir(filepath.Join(root, "a/b"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "x")
	if err := os.Symlink(filepath.Join(root, "a/b"), link); err != nil {
		t.Fatal(err)
	}
	res, err := Run(context.Background(), Options{Dir: link}, "../h.sh")
	if err != nil || string(res.Stdout) != "real\n" {
		t.Fatalf("got %q, %v", res.Stdout, err)
	}
}

func TestAuditC1DotDotDirFromSymlinkedCwd(t *testing.T) {
	root := t.TempDir()
	script(t, root, "a/c/h.sh", "real")
	script(t, root, "c/h.sh", "lexical")
	if err := os.Mkdir(filepath.Join(root, "a/b"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "x")
	if err := os.Symlink(filepath.Join(root, "a/b"), link); err != nil {
		t.Fatal(err)
	}
	t.Chdir(link)
	res, err := Run(context.Background(), Options{Dir: "../c"}, "./h.sh")
	if err != nil || string(res.Stdout) != "real\n" {
		t.Fatalf("got %q, %v", res.Stdout, err)
	}
}

func TestRunRelativeProgramWithoutDir(t *testing.T) {
	rigDir := t.TempDir()
	script(t, rigDir, "scripts/h.sh", "rig")
	t.Chdir(rigDir)
	res, err := Run(context.Background(), Options{}, "scripts/h.sh")
	if err != nil || string(res.Stdout) != "rig\n" {
		t.Fatalf("got %q, %v", res.Stdout, err)
	}
}

// runLeavingChild runs a shell that exits with code at once and leaves a child
// holding stdout past the deadline. The child is killed by pid afterwards.
func runLeavingChild(t *testing.T, code int) (Result, error) {
	t.Helper()
	pidFile := filepath.Join(t.TempDir(), "pid")
	t.Cleanup(func() {
		b, err := os.ReadFile(pidFile)
		if err != nil {
			return
		}
		if pid, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && pid > 1 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	sh := "sleep 30 & echo $! > '" + pidFile + "'; echo out; exit " + strconv.Itoa(code)
	// The deadline falls inside Run's wait for the open pipe.
	return Run(context.Background(), Options{Timeout: time.Second}, "sh", "-c", sh)
}

func TestAuditC2ExitZeroWithPipeHeldPastDeadline(t *testing.T) {
	res, err := runLeavingChild(t, 0)
	if err != nil || string(res.Stdout) != "out\n" {
		t.Fatalf("got %q, %v", res.Stdout, err)
	}
}

func TestAuditC2ExitCodeWithPipeHeldPastDeadline(t *testing.T) {
	_, err := runLeavingChild(t, 3)
	var ee *ExitError
	if !errors.As(err, &ee) || ee.Code != 3 {
		t.Fatalf("err = %v, want exit 3", err)
	}
}

func TestRunReportsDroppedOutput(t *testing.T) {
	over := strconv.Itoa(maxOutput + 1)
	res, err := Run(context.Background(), Options{}, "head", "-c", over, "/dev/zero")
	if err != nil || len(res.Stdout) != maxOutput || !res.StdoutTruncated || res.StderrTruncated {
		t.Fatalf("stdout: %d bytes, truncated %v/%v, %v", len(res.Stdout), res.StdoutTruncated, res.StderrTruncated, err)
	}
	res, err = Run(context.Background(), Options{}, "sh", "-c", "head -c "+over+" /dev/zero >&2")
	if err != nil || len(res.Stderr) != maxOutput || !res.StderrTruncated || res.StdoutTruncated {
		t.Fatalf("stderr: %d bytes, truncated %v/%v, %v", len(res.Stderr), res.StdoutTruncated, res.StderrTruncated, err)
	}
}
