package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/AindriuB/rig/internal/hookstate"
	"github.com/AindriuB/rig/internal/store"
)

const hooksInitUsage = "usage: rig hooks init <hook> [--json] [--repo <dir>]"

var errHasCursor = errors.New("hook already has a cursor")

// hooksInit saves a new from: now hook's cursor at the current tips, so every
// event written after it is delivered. It takes no lease and runs no program.
func (a *app) hooksInit(ctx context.Context, args []string) int {
	fs := newFlags()
	repoFlag, asJSON := fs.str("--repo"), fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) != 1 {
		return a.fail("hooks init", "%s", hooksInitUsage)
	}
	w, err := a.openWorkPlain(ctx, *repoFlag, true)
	if err != nil {
		return a.storeFail("hooks init", err)
	}
	h, ok, err := a.queuedHook(ctx, w, pos[0])
	if err != nil {
		return a.fail("hooks init", "%v", err)
	}
	if !ok {
		_, _ = fmt.Fprintf(a.stderr, "rig hooks init: no queued hook named %q\n", pos[0])
		return 1
	}
	i := w.hookIndex(h.name)
	if w.wf.Hooks[i].From == "start" {
		_, _ = fmt.Fprintf(a.stderr, "rig hooks init: %s is from: start; it needs no init\n", h.name)
		return 1
	}
	feeder, ok := w.st.(store.Feeder)
	if !ok {
		return a.fail("hooks init", "this store cannot list events across tasks")
	}
	// Feed may name a damaged log: hold it, so no output is awaited under the
	// state lock.
	stderr := a.stderr
	var held bytes.Buffer
	a.stderr = &held
	err = hookstate.Update(h.path, func(s *hookstate.State) error {
		if s.Cursor != nil {
			return errHasCursor
		}
		cur, err := effectiveCursor(ctx, feeder, w.wf.Hooks[i].From, s)
		if err != nil {
			return err
		}
		s.Cursor = cloneCursor(cur)
		return nil
	})
	a.stderr = stderr
	if held.Len() > 0 {
		_, _ = stderr.Write(held.Bytes())
	}
	if errors.Is(err, errHasCursor) {
		_, _ = fmt.Fprintf(a.stderr, "rig hooks init: %s already has a cursor; it delivers from there\n", h.name)
		return 1
	}
	if err != nil {
		return a.fail("hooks init", "%v", err)
	}
	if *asJSON {
		b, _ := json.Marshal(struct {
			Hook string `json:"hook"`
			Set  bool   `json:"set"`
		}{h.name, true})
		_, _ = fmt.Fprintln(a.stdout, string(b))
		return 0
	}
	_, _ = fmt.Fprintf(a.stdout, "%s: cursor set at the current tips\n", h.name)
	return 0
}
