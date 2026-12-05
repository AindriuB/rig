// Package claim holds the pure parts of a task claim: the holder token, the
// machine id, and the judgement of a held token from the asking session.
// Age never frees a claim, so nothing here takes a time.
package claim

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/AindriuB/rig/internal/proc"
)

// Holder identifies one session on one machine.
type Holder struct {
	Machine string
	PID     int
	Start   uint64
	Session string
}

// Sentinels for an invalid holder; task 109 reports them as holder-invalid.
var (
	ErrNoPID      = errors.New("claim: pid must be at least 1")
	ErrNotRunning = errors.New("claim: no such process")
	ErrSession    = errors.New("claim: session must not contain '/'")
	ErrToken      = errors.New("claim: malformed holder token")
)

// NewHolder builds the holder for pid, reading its start time.
func NewHolder(machine string, pid int, session string) (Holder, error) {
	if pid < 1 {
		return Holder{}, ErrNoPID
	}
	if strings.Contains(session, "/") {
		return Holder{}, ErrSession
	}
	start, alive, err := proc.StartTime(pid)
	if err != nil {
		return Holder{}, err
	}
	if !alive {
		return Holder{}, ErrNotRunning
	}
	return Holder{Machine: machine, PID: pid, Start: start, Session: session}, nil
}

// Token is <machine>/<pid>/<start>/<session>.
func (h Holder) Token() string {
	return h.Machine + "/" + strconv.Itoa(h.PID) + "/" + strconv.FormatUint(h.Start, 10) + "/" + h.Session
}

// ParseToken reverses Token.
func ParseToken(s string) (Holder, error) {
	p := strings.Split(s, "/")
	if len(p) != 4 || p[0] == "" {
		return Holder{}, ErrToken
	}
	pid, err := strconv.Atoi(p[1])
	if err != nil || pid < 1 {
		return Holder{}, ErrToken
	}
	start, err := strconv.ParseUint(p[2], 10, 64)
	if err != nil {
		return Holder{}, ErrToken
	}
	return Holder{Machine: p[0], PID: pid, Start: start, Session: p[3]}, nil
}

// MachineID returns the id in <dir>/machine-id, creating it on first use. A
// caller that loses the create race reads the winner's id.
func MachineID(dir string) (string, error) {
	path := filepath.Join(dir, "machine-id")
	for range 3 {
		if b, err := os.ReadFile(path); err == nil {
			if id := strings.TrimSpace(string(b)); id != "" {
				return id, nil
			}
		} else if !os.IsNotExist(err) {
			return "", err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
		var raw [16]byte
		if _, err := rand.Read(raw[:]); err != nil {
			return "", err
		}
		id := hex.EncodeToString(raw[:])
		tmp, err := os.CreateTemp(dir, "machine-id-*.tmp")
		if err != nil {
			return "", err
		}
		_, werr := tmp.WriteString(id)
		if cerr := tmp.Close(); werr == nil {
			werr = cerr
		}
		// Link publishes the complete file or fails with EEXIST, so no reader sees it empty.
		if werr == nil {
			werr = os.Link(tmp.Name(), path)
		}
		_ = os.Remove(tmp.Name())
		if os.IsExist(werr) {
			continue
		}
		if werr != nil {
			return "", werr
		}
		return id, nil
	}
	return "", fmt.Errorf("claim: machine id at %s stayed empty", path)
}

// Judgement is how the asking session sees a held token.
type Judgement int

// The four judgements of a held token.
const (
	Own Judgement = iota
	Live
	Dead
	Unknown
)

func (j Judgement) String() string {
	return [...]string{"own", "live", "dead", "unknown"}[j]
}

// Judge judges held from asker. A liveness error counts as live.
func Judge(asker Holder, held string, start func(int) (uint64, bool, error)) Judgement {
	if held == asker.Token() {
		return Own
	}
	h, err := ParseToken(held)
	if err != nil || h.Machine != asker.Machine {
		return Unknown
	}
	s, alive, err := start(h.PID)
	if err != nil {
		return Live
	}
	if !alive || s != h.Start {
		return Dead
	}
	return Live
}

// Decide applies the claim and take-over table. current is nil when no claim
// exists. code is claim-held or claim-superseded when allow is false.
func Decide(op string, current *string, j Judgement) (allow bool, code string) {
	if current == nil {
		if op == "take-over" {
			return false, "claim-superseded"
		}
		return true, ""
	}
	switch j {
	case Own, Dead:
		return true, ""
	case Unknown:
		if op == "take-over" {
			return true, ""
		}
	}
	return false, "claim-held"
}
