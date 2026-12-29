package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/AindriuB/rig/internal/errcode"
	"github.com/AindriuB/rig/internal/store"
	"github.com/AindriuB/rig/internal/task"
)

const usageUsage = "usage: rig task usage <task> --source <name> --model <id> --session <id> [--agent <id>] [--agent-type <name>] --input <n> --output <n> [--cache-read <n>] [--cache-write <n>] [--cache-write-5m <n>] [--cache-write-1h <n>] [--reasoning <n>] [--actor <name>] [--once <k>] [--json] [--repo <dir>]"

// taskUsage implements `rig task usage`. Exit 0: recorded, or already
// recorded. Exit 2: any error. It never exits 1 and does not look at the claim.
func (a *app) taskUsage(ctx context.Context, args []string) int {
	const cmd = "task usage"
	fs := newFlags()
	actorOK := a.actorFlags(fs)
	onceOK := a.onceFlag(fs, cmd, args)
	repo := fs.str("--repo")
	asJSON := fs.boolean("--json")
	var d store.UsageData
	names := []struct {
		flag     string
		v        *string
		required bool
		dst      *string
	}{
		{"--source", fs.str("--source"), true, &d.Source},
		{"--model", fs.str("--model"), true, &d.Model},
		{"--session", fs.str("--session"), true, &d.Session},
		{"--agent", fs.str("--agent"), false, &d.Agent},
		{"--agent-type", fs.str("--agent-type"), false, &d.AgentType},
	}
	counts := []struct {
		flag     string
		v        *string
		required bool
		dst      **int64
	}{
		{"--input", fs.str("--input"), true, &d.Tokens.Input},
		{"--output", fs.str("--output"), true, &d.Tokens.Output},
		{"--cache-read", fs.str("--cache-read"), false, &d.Tokens.CacheRead},
		{"--cache-write", fs.str("--cache-write"), false, &d.Tokens.CacheWrite},
		{"--cache-write-5m", fs.str("--cache-write-5m"), false, &d.Tokens.CacheWrite5m},
		{"--cache-write-1h", fs.str("--cache-write-1h"), false, &d.Tokens.CacheWrite1h},
		{"--reasoning", fs.str("--reasoning"), false, &d.Tokens.Reasoning},
	}
	pos, err := fs.parse(args)
	if err != nil {
		return a.fail(cmd, "%v", err)
	}
	if len(pos) != 1 {
		return a.failUsage(cmd, "%s", usageUsage)
	}
	if err := actorOK(); err != nil {
		return a.fail(cmd, "%v", err)
	}
	if err := onceOK(); err != nil {
		return a.fail(cmd, "%v", err)
	}
	given := map[string]bool{}
	for _, n := range fs.given {
		given[n] = true
	}
	for _, f := range names {
		if !f.required && !given[f.flag] {
			continue
		}
		if err := checkUsageName(f.flag, *f.v); err != nil {
			return a.fail(cmd, "%v", err)
		}
		*f.dst = *f.v
	}
	for _, f := range counts {
		if !given[f.flag] {
			if f.required {
				return a.failUsage(cmd, "%s is required", f.flag)
			}
			continue
		}
		n, err := strconv.ParseUint(*f.v, 10, 63)
		if err != nil {
			return a.failUsage(cmd, "%s must be a whole number from 0 to 9223372036854775807", f.flag)
		}
		v := int64(n)
		*f.dst = &v
	}
	if r := d.Tokens.Reasoning; r != nil && *r > *d.Tokens.Output {
		return a.failUsage(cmd, "--reasoning is part of --output and must not be above it")
	}
	w, t, err := a.openTask(ctx, *repo, pos[0])
	if err != nil {
		return a.storeFail(cmd, err)
	}
	after, recorded, err := task.RecordUsage(ctx, w.st, t.ID, d)
	if err != nil {
		return a.storeFail(cmd, err)
	}
	if *asJSON {
		return a.printJSON(struct {
			Task     string          `json:"task"`
			Recorded bool            `json:"recorded"`
			Usage    store.UsageData `json:"usage"`
		}{after.Short, recorded, d})
	}
	said := "recorded"
	if !recorded {
		said = "already recorded"
	}
	_, _ = fmt.Fprintf(a.stdout, "%s  %s  %s  %d  %s\n", taskName(after.Slug, after.Short), d.Source, d.Model, d.Tokens.Total(), said)
	return 0
}

// checkUsageName refuses a name the log would not keep as given, or that would
// make a second record. The message never holds the value.
func checkUsageName(flag, v string) error {
	switch {
	case strings.TrimSpace(v) == "":
		return errcode.Usagef("%s must not be empty", flag)
	case !utf8.ValidString(v) || strings.IndexFunc(v, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r)
	}) >= 0:
		return errcode.Usagef("%s must be UTF-8 with no control, format or line-separator characters", flag)
	case strings.TrimSpace(v) != v:
		return errcode.Usagef("%s must not start or end with a space", flag)
	}
	return nil
}

// usageText is the usage table as `rig task show` prints it: names on the
// left, numbers on the right, two spaces between columns.
func usageText(records []store.UsageData) string {
	rows := task.UsageRows(records)
	var widths []int
	for _, row := range rows {
		row[0] = escapeControl(row[0])
		for i, cell := range row {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], utf8.RuneCountInString(cell))
		}
	}
	var b strings.Builder
	for _, row := range rows {
		for i, cell := range row {
			pad := strings.Repeat(" ", widths[i]-utf8.RuneCountInString(cell))
			if i == 0 {
				b.WriteString(cell + pad)
			} else {
				b.WriteString("  " + pad + cell)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}
