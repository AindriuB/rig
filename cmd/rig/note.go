package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/AindriuB/rig/internal/head"
	"github.com/AindriuB/rig/internal/store"
)

const noteUsage = `usage: rig note add [<task>] --kind <k> --text <text> [--sha <sha>] [--actor <name>] [--once <k>] [--json] [--repo <dir>]
       rig note list [<task>] [--kind <k>] [--limit <n>] [--json] [--repo <dir>]`

// note implements `rig note add|list`.
func (a *app) note(ctx context.Context, args []string) int {
	if len(args) > 0 {
		ctx = withCmd(ctx, "note "+args[0])
	}
	if len(args) == 0 {
		return a.groupHelp("note", "")
	}
	switch args[0] {
	case "add":
		return a.noteAdd(ctx, args[1:])
	case "list":
		return a.noteList(ctx, args[1:])
	}
	return a.groupHelp("note", args[0])
}

func (a *app) noteAdd(ctx context.Context, args []string) int {
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	onceOK := a.onceFlag(fs, "note add", args)
	repoFlag, jsonOut := fs.str("--repo"), fs.boolean("--json")
	kind, text, sha := fs.str("--kind"), fs.str("--text"), fs.str("--sha")
	pos, err := fs.parse(args)
	if err != nil || len(pos) > 1 || *kind == "" || strings.TrimSpace(*text) == "" {
		return a.fail("note add", "%s", noteUsage)
	}
	if err := actorOK(); err != nil {
		return a.fail("note add", "%v", err)
	}
	if err := onceOK(); err != nil {
		return a.fail("note add", "%v", err)
	}
	if len(pos) == 0 && *sha != "" {
		return a.failUsage("note add", "--sha needs a task: a repository note has no branch head")
	}
	if code := a.checkShaFormat("note add", *sha); code != 0 {
		return code
	}
	w, err := a.openWork(ctx, *repoFlag, true)
	if err != nil {
		return a.storeFail("note add", err)
	}
	if code, ok := a.checkShaCommit(ctx, "note add", w, *sha); !ok {
		return code
	}
	n := store.Note{Kind: *kind, Text: *text, Sha: *sha}
	if len(pos) == 1 {
		n.Task = pos[0]
	}
	var got store.Note
	if n.Sha != "" {
		got, err = addShaNote(ctx, w.st, n)
	} else {
		got, err = w.st.AddNote(ctx, n)
	}
	if err != nil {
		return a.storeFail("note add", err)
	}
	if *jsonOut {
		return a.printJSON(got)
	}
	_, _ = fmt.Fprintf(a.stdout, "%s %s\n", got.Short, got.Kind)
	return 0
}

// addShaNote appends a note that carries a sha to its task's log. AddNote does
// not pass the sha on, so the note goes in as an event.
func addShaNote(ctx context.Context, st store.Store, n store.Note) (store.Note, error) {
	ev, err := store.NewEvent(store.KindNote, store.NoteData{Kind: n.Kind, Text: n.Text, Sha: n.Sha})
	if err != nil {
		return store.Note{}, err
	}
	task, evs, err := st.UpdateEvents(ctx, n.Task, func(store.Task, []store.Finding) ([]store.Event, error) {
		return []store.Event{ev}, nil
	})
	if err != nil {
		return store.Note{}, err
	}
	if len(evs) != 1 {
		return store.Note{}, errors.New("the new note is missing from the store")
	}
	notes, err := st.Notes(ctx, store.NoteFilter{Task: task.ID})
	if err != nil {
		return store.Note{}, err
	}
	for _, x := range notes {
		if x.ID == evs[0].ID {
			return x, nil
		}
	}
	return store.Note{}, errors.New("the new note is missing from the store")
}

func (a *app) noteList(ctx context.Context, args []string) int {
	fs := newFlags()
	repoFlag, jsonOut := fs.str("--repo"), fs.boolean("--json")
	kind, limit := fs.str("--kind"), fs.str("--limit")
	pos, err := fs.parse(args)
	if err != nil || len(pos) > 1 {
		return a.fail("note list", "%s", noteUsage)
	}
	n := 0
	if *limit != "" {
		if n, err = strconv.Atoi(*limit); err != nil || n < 0 {
			return a.failUsage("note list", "--limit wants a non-negative integer, got %q", *limit)
		}
	}
	w, err := a.openWork(ctx, *repoFlag, true)
	if err != nil {
		return a.storeFail("note list", err)
	}
	f := store.NoteFilter{Kind: *kind, Limit: n}
	if len(pos) == 1 {
		f.Task = pos[0]
	}
	notes, err := w.st.Notes(ctx, f)
	if err != nil {
		return a.storeFail("note list", err)
	}
	if notes == nil {
		notes = []store.Note{}
	}
	type listed struct {
		store.Note
		Stale       *bool  `json:"stale,omitempty"`
		StaleReason string `json:"staleReason,omitempty"`
	}
	sl := staleness{w: w}
	rows := make([]listed, 0, len(notes))
	sts := make([]*head.Status, len(notes))
	for i, x := range notes {
		st, err := sl.of(ctx, x.Task, x.Sha)
		if err != nil {
			return a.storeFail("note list", err)
		}
		sts[i] = st
		row := listed{Note: x}
		if st != nil {
			row.Stale, row.StaleReason = &st.Stale, st.Reason
		}
		rows = append(rows, row)
	}
	if *jsonOut {
		return a.printJSON(rows)
	}
	for i, x := range notes {
		_, _ = fmt.Fprintf(a.stdout, "%s  %s  %s%s\n", x.Short, x.Kind, x.Text, staleSuffix(sts[i]))
	}
	return 0
}
