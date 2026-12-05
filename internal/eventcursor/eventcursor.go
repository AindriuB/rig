// Package eventcursor names the cursors of rig events and says where they live.
package eventcursor

import (
	"fmt"
	"path/filepath"
	"regexp"
)

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)

// ValidName reports whether name may name a cursor.
func ValidName(name string) bool { return nameRE.MatchString(name) }

// Path is the file of the cursor called name, under the repository's common
// dir. It rejects a name that does not match the rule.
func Path(common, name string) (string, error) {
	if !ValidName(name) {
		return "", fmt.Errorf("invalid cursor name %q: use lowercase letters, digits and '-', 1 to 40 characters, not starting with '-'", name)
	}
	return filepath.Join(common, "rig", "cursors", name), nil
}
