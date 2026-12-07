package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/AindriuB/rig/internal/eventcursor"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/workflow"
)

const eventsUsage = "usage: rig events [--cursor <name> | --cursor-file <file> | --since <file>] [--from-start] [--follow] [--json] [--repo <dir>]"

// followEvery is how often --follow scans for new events.
const followEvery = time.Second

// recentEvents is how many events a plain rig events prints.
const recentEvents = 20

func init() {
	// Registered here so this command's flags stay with it.
	for _, n := range []string{"--cursor", "--cursor-file", "--follow", "--from-start", "--since"} {
		knownOptions[n] = true
	}
}

// eventLine is one --json item of rig events.
type eventLine struct {
	Format int                `json:"format"`
	Event  store.Event        `json:"event"`
	Task   *workflow.TaskView `json:"task"`
}

// events prints every event across all tasks and the repository's notes,
// resuming from a cursor and optionally following new ones. With no cursor
// flag it prints the last recentEvents events and writes nothing.
func (a *app) events(ctx context.Context, args []string) int {
	fs := newFlags()
	repoFlag, since, cursorFile, cursorName := fs.str("--repo"), fs.str("--since"), fs.str("--cursor-file"), fs.str("--cursor")
	fromStart, follow, jsonOut := fs.boolean("--from-start"), fs.boolean("--follow"), fs.boolean("--json")
	pos, err := fs.parse(args)
	if err != nil || len(pos) > 0 {
		return a.fail("events", "%s", eventsUsage)
	}
	nflags := 0
	for _, v := range []string{*since, *cursorFile, *cursorName} {
		if v != "" {
			nflags++
		}
	}
	if nflags > 1 {
		return a.failUsage("events", "--cursor, --cursor-file and --since are exclusive; %s", eventsUsage)
	}
	if *cursorName != "" && !eventcursor.ValidName(*cursorName) {
		_, err := eventcursor.Path("", *cursorName)
		return a.failUsage("events", "%v", err)
	}
	w, err := a.openWorkPlain(ctx, *repoFlag, true)
	if err != nil {
		return a.storeFail("events", err)
	}
	feeder, ok := w.st.(store.Feeder)
	if !ok {
		return a.fail("events", "this store cannot list events across tasks")
	}
	path := *since
	if path == "" {
		path = *cursorFile
	}
	if *cursorName != "" {
		common, err := w.repo.CommonDir(ctx)
		if err != nil {
			return a.fail("events", "%v", err)
		}
		if path, err = eventcursor.Path(common, *cursorName); err != nil {
			return a.failUsage("events", "%v", err)
		}
	}
	save := *cursorFile != "" || *cursorName != ""
	// No cursor flag, no --follow: print the tail of everything.
	recent := path == "" && !*follow && !*fromStart
	var cur *store.Cursor
	if path != "" {
		if cur, err = store.LoadCursor(path); err != nil {
			return a.fail("events", "%v", err)
		}
	}
	if cur == nil && (*fromStart || recent) {
		cur = store.NewCursor()
	}
	held := map[string]bool{}
	for {
		res, err := feeder.Feed(ctx, cur)
		if err != nil {
			if ctx.Err() != nil {
				return 0
			}
			return a.storeFail("events", err)
		}
		now := map[string]bool{}
		for _, h := range res.Held {
			now[h.Name] = true
			if !held[h.Name] {
				_, _ = fmt.Fprintf(a.stderr, "rig events: %s held: %d unreadable lines in its log\n", h.Name, h.Skipped)
			}
		}
		for name := range held {
			if !now[name] {
				_, _ = fmt.Fprintf(a.stderr, "rig events: %s no longer held\n", name)
			}
		}
		held = now
		items := res.Items
		if recent && len(items) > recentEvents {
			items = items[len(items)-recentEvents:]
		}
		for _, it := range items {
			if err := a.printEvent(w.wf, it, *jsonOut); err != nil {
				return a.fail("events", "%v", err)
			}
		}
		cur = res.Next
		if save {
			if *cursorName != "" {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					return a.fail("events", "%v", err)
				}
			}
			if err := cur.Save(path); err != nil {
				return a.fail("events", "%v", err)
			}
		}
		if !*follow {
			return 0
		}
		select {
		case <-ctx.Done():
			return 0
		case <-time.After(followEvery):
		}
	}
}

// printEvent writes one item. The task is shown as recorded right after the
// event, so State equals RecordedState and there is no branch head.
func (a *app) printEvent(wf *workflow.Workflow, it store.FeedItem, asJSON bool) error {
	if !asJSON {
		slug := "-"
		if it.Task != nil {
			slug = it.Task.Slug
		}
		_, err := fmt.Fprintf(a.stdout, "%s %s %s %s\n", it.Event.Time.Format(time.RFC3339), slug, it.Event.Kind, it.Event.Actor)
		return err
	}
	line := eventLine{Format: 1, Event: it.Event}
	if it.Task != nil {
		v := wf.View(*it.Task, "")
		v.State, v.HeadSha = v.RecordedState, ""
		line.Task = &v
	}
	b, err := json.Marshal(line)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(a.stdout, "%s\n", b)
	return err
}
