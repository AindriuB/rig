package task

import (
	"context"
	"math"
	"reflect"
	"slices"
	"strconv"

	"github.com/AindriuB/rig/internal/store"
)

// RecordUsage writes d as the record for its key on the task ref, unless the
// current one already has the same values. It reports whether it wrote. It
// does not look at the claim or the state.
func RecordUsage(ctx context.Context, st store.Store, ref string, d store.UsageData) (store.Task, bool, error) {
	recorded := false
	after, err := st.Update(ctx, ref, func(cur store.Task, _ []store.Finding) ([]store.Event, error) {
		// The store may call this again, so every call sets recorded.
		recorded = !slices.ContainsFunc(cur.Usage, func(u store.UsageData) bool {
			return u.Key() == d.Key() && reflect.DeepEqual(u, d)
		})
		if !recorded {
			return nil, nil
		}
		e, err := store.NewEvent(store.KindUsage, d)
		if err != nil {
			return nil, err
		}
		return []store.Event{e}, nil
	})
	return after, recorded && err == nil, err
}

// usageCells are one table row's sums: input, cache read, cache write, output
// and total. A nil sum is one no record reported.
type usageCells [5]*int64

func (c *usageCells) add(t store.UsageTokens) {
	total := t.Total()
	for i, counts := range [len(c)][]*int64{
		{t.Input}, {t.CacheRead}, {t.CacheWrite, t.CacheWrite5m, t.CacheWrite1h}, {t.Output}, {&total},
	} {
		for _, n := range counts {
			if n == nil {
				continue
			}
			if c[i] == nil {
				c[i] = new(int64)
			}
			*c[i] += min(*n, math.MaxInt64-*c[i])
		}
	}
}

func (c usageCells) row(name string) []string {
	row := []string{name}
	for _, n := range c {
		if n == nil {
			row = append(row, "-")
			continue
		}
		s := strconv.FormatInt(*n, 10)
		for i := len(s) - 3; i > 0; i -= 3 {
			s = s[:i] + "," + s[i:]
		}
		row = append(row, s)
	}
	return row
}

// UsageRows is the usage table: the header, one row for each model sorted by
// name, and the total. Model names are not escaped.
func UsageRows(records []store.UsageData) [][]string {
	var total usageCells
	byModel := map[string]*usageCells{}
	for _, r := range records {
		if byModel[r.Model] == nil {
			byModel[r.Model] = &usageCells{}
		}
		byModel[r.Model].add(r.Tokens)
		total.add(r.Tokens)
	}
	models := make([]string, 0, len(byModel))
	for m := range byModel {
		models = append(models, m)
	}
	slices.Sort(models)
	rows := [][]string{{"model", "input", "cache read", "cache write", "output", "total"}}
	for _, m := range models {
		rows = append(rows, byModel[m].row(m))
	}
	return append(rows, total.row("total"))
}
