package hookstate

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/AindriuB/rig/internal/proc"
)

// Holder is who a lease names.
type Holder struct {
	PID   int       `json:"pid"`
	Start uint64    `json:"start"` // process start time, in the platform's own unit
	Token string    `json:"token"`
	Beat  time.Time `json:"beat"`
	// Machine is the holder's machine id; empty when unknown.
	Machine string `json:"machine,omitempty"`
}

// Stale is how old a heartbeat may be before another machine's runner is not
// counted as running. The no-runner warning applies it to this machine's too.
const Stale = 2 * time.Minute

// WatchFor is how long another machine's old lease must stay unchanged before
// it is taken over. It must be longer than a runner's heartbeat interval.
const WatchFor = 45 * time.Second

// watchGap is the longest pause between two looks of one watch.
const watchGap = 10 * time.Second

// HeldError reports that the lease is held, or may be.
type HeldError struct {
	Holder Holder
	// Watched says that the holder is another machine's with an old heartbeat:
	// more looks with the same Watch take the lease if it does not change.
	Watched bool
}

func (e *HeldError) Error() string {
	return fmt.Sprintf("hook is delivered by pid %d (last heartbeat %s)", e.Holder.PID, e.Holder.Beat.Format(time.RFC3339))
}

// ErrTakenOver is what Touch returns when the lease now names another holder
// or is gone. Any other Touch error leaves the lease this process's.
var ErrTakenOver = errors.New("was taken over")

// Lease is a held hook lease.
type Lease struct {
	path string
	me   Holder
}

func leasePath(dir, hook string) string { return filepath.Join(dir, hook+".lease") }

// ownID is the optional machine id the functions below take.
func ownID(machine []string) string {
	if len(machine) == 0 {
		return ""
	}
	return machine[0]
}

// elsewhere reports whether h is known to be on another machine than machine.
func elsewhere(h Holder, machine string) bool {
	return h.Machine != "" && machine != "" && h.Machine != machine
}

// holderLive judges the lease at now for a caller on machine. A pid means
// nothing on another machine, so that holder is live while its beat is younger
// than Stale; Acquire also watches an older one. Otherwise, or when either id
// is unknown, a lease is never stale by age, only when its process is gone or
// its pid belongs to one started at another time.
func holderLive(h Holder, machine string, now time.Time) bool {
	if elsewhere(h, machine) {
		return now.Sub(h.Beat) < Stale
	}
	start, alive, err := proc.StartTime(h.PID)
	if err != nil {
		return true // cannot tell: keep the lease rather than steal it
	}
	return alive && start == h.Start
}

func readLease(path string) (*Holder, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var h Holder
	if err := json.Unmarshal(b, &h); err != nil {
		return nil, nil //nolint:nilerr // unreadable lease names no process: stale
	}
	return &h, nil
}

// Watch is one caller's looks at one hook's lease. It never leaves memory. The
// zero value is ready to use; it is not safe for concurrent use.
type Watch struct {
	// Now is the clock, time.Now when nil.
	Now func() time.Time

	holder Holder    // what every look since saw
	since  time.Time // when the watch started; zero when there is none
	last   time.Time // the previous look
	wall   time.Time // last on the wall clock alone
}

// SameBeat reports whether o is the same holder at the same heartbeat.
func (h Holder) SameBeat(o Holder) bool { return h.Token == o.Token && h.Beat.Equal(o.Beat) }

// ended records a look at now that saw h, and reports whether h has stayed
// unchanged for WatchFor. since and last must keep their monotonic reading, so
// a stepped clock cannot end a watch. That reading stands still while a machine
// sleeps, so a gap is looked for on the wall clock too.
func (w *Watch) ended(h Holder, now time.Time) bool {
	wall := now.Round(0)
	if w.since.IsZero() || !h.SameBeat(w.holder) || now.Sub(w.last) > watchGap || wall.Sub(w.wall) > watchGap {
		w.holder, w.since = h, now
	}
	w.last, w.wall = now, wall
	return now.Sub(w.since) >= WatchFor
}

// Acquire is a single look with no watch behind it: given this machine's id,
// it never takes a lease that names another one. Leave machine out when the id
// cannot be read; every lease is then judged by its process.
func Acquire(dir, hook string, machine ...string) (*Lease, error) {
	return new(Watch).Acquire(dir, hook, ownID(machine))
}

// Acquire looks at hook's lease in dir once and takes it if it can; it never
// waits. If the lease is held, it returns a *HeldError naming the holder. A
// stale lease is judged and taken over under one short lock, so of any number
// of racing callers exactly one wins, and no heartbeat lands in between.
// Another machine's old lease is taken by the look that ends the watch.
func (w *Watch) Acquire(dir, hook, machine string) (*Lease, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("acquire lease: %w", err)
	}
	path := leasePath(dir, hook)
	unlock, err := lockFile(path + ".lock")
	if err != nil {
		return nil, fmt.Errorf("acquire lease: %w", err)
	}
	defer unlock()
	h, err := readLease(path)
	if err != nil {
		return nil, fmt.Errorf("acquire lease: %w", err)
	}
	clock := w.Now
	if clock == nil {
		clock = time.Now
	}
	now := clock()
	if h != nil {
		if holderLive(*h, machine, now) {
			w.since = time.Time{}
			return nil, &HeldError{Holder: *h}
		}
		if elsewhere(*h, machine) && !w.ended(*h, now) {
			return nil, &HeldError{Holder: *h, Watched: true}
		}
	}
	pid := os.Getpid()
	start, _, err := proc.StartTime(pid)
	if err != nil {
		return nil, fmt.Errorf("acquire lease: %w", err)
	}
	var tok [8]byte
	if _, err := rand.Read(tok[:]); err != nil {
		return nil, fmt.Errorf("acquire lease: %w", err)
	}
	l := &Lease{path: path, me: Holder{PID: pid, Start: start, Token: hex.EncodeToString(tok[:]), Beat: now.UTC(), Machine: machine}}
	if err := writeAtomic(path, l.me); err != nil {
		return nil, fmt.Errorf("acquire lease: %w", err)
	}
	return l, nil
}

// Touch rewrites the heartbeat time. The beat is what keeps the lease for
// callers on other machines; it has no part in how this machine judges it. It
// fails if the lease is no longer this process's.
func (l *Lease) Touch() error {
	unlock, err := lockFile(l.path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	h, err := readLease(l.path)
	if err != nil {
		return err
	}
	if h == nil || h.Token != l.me.Token {
		return fmt.Errorf("lease %s: %w", l.path, ErrTakenOver)
	}
	l.me.Beat = time.Now().UTC()
	return writeAtomic(l.path, l.me)
}

// Release removes the lease only if this process still owns it.
func (l *Lease) Release() error {
	unlock, err := lockFile(l.path + ".lock")
	if err != nil {
		return err
	}
	defer unlock()
	h, err := readLease(l.path)
	if err != nil {
		return err
	}
	if h == nil || h.Token != l.me.Token {
		return nil
	}
	if err := os.Remove(l.path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// Beat returns the holder's last heartbeat and whether it is live, by the same
// rule as Inspect. With no lease it returns the zero time and false.
func Beat(dir, hook string, machine ...string) (time.Time, bool, error) {
	path := leasePath(dir, hook)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return time.Time{}, false, nil
	}
	// Read under the lock: on Windows an open reader would make the holder's
	// rename fail.
	unlock, err := lockFile(path + ".lock")
	if err != nil {
		return time.Time{}, false, err
	}
	defer unlock()
	h, err := readLease(path)
	if err != nil {
		return time.Time{}, false, err
	}
	if h == nil {
		return time.Time{}, false, nil
	}
	return h.Beat, holderLive(*h, ownID(machine), time.Now()), nil
}
