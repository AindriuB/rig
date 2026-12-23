package hookstate

import (
	"os"
	"time"
)

// Inspect returns hook's lease holder and whether it is live. It reads once and
// cannot watch, so another machine's lease is not live once its beat is Stale
// old. With no lease it returns nil and false. machine is as for Acquire.
func Inspect(dir, hook string, machine ...string) (*Holder, bool, error) {
	path := leasePath(dir, hook)
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil, false, nil
	}
	unlock, err := lockFile(path + ".lock")
	if err != nil {
		return nil, false, err
	}
	defer unlock()
	h, err := readLease(path)
	if err != nil || h == nil {
		return nil, false, err
	}
	return h, holderLive(*h, ownID(machine), time.Now()), nil
}
