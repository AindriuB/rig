// Package repos records which repositories on this machine use rig, one file
// each under <rig dir>/repos. Nothing in rig reads them.
package repos

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Record makes sure the file for the repository at commonDir exists, leaving
// one that is there alone. It takes no lock and does not sync: two first
// writers rename the same bytes.
func Record(rigDir, commonDir string) error {
	sum := sha256.Sum256([]byte(commonDir))
	dir := filepath.Join(rigDir, "repos")
	path := filepath.Join(dir, hex.EncodeToString(sum[:8]))
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	data, err := json.Marshal(struct {
		V         int    `json:"v"`
		CommonDir string `json:"commonDir"`
	}{1, commonDir})
	if err != nil {
		return err
	}
	// 0700, so rig login still accepts a rig dir made here.
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp*") // mode 0600
	if err != nil {
		return err
	}
	_, werr := f.Write(append(data, '\n'))
	err = errors.Join(werr, f.Close())
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}
