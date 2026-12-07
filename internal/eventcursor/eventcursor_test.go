package eventcursor

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestValidName(t *testing.T) {
	for name, want := range map[string]bool{
		"w": true, "a-b-1": true, "0": true, strings.Repeat("a", 40): true,
		"": false, "A": false, "-x": false, "a/b": false, "../x": false, "a.b": false, strings.Repeat("a", 41): false,
	} {
		if got := ValidName(name); got != want {
			t.Errorf("ValidName(%q) = %v", name, got)
		}
	}
}

func TestPath(t *testing.T) {
	p, err := Path("/c", "w")
	if err != nil || p != filepath.Join("/c", "rig", "cursors", "w") {
		t.Fatalf("%q %v", p, err)
	}
	if _, err := Path("/c", "../x"); err == nil {
		t.Fatal("accepted a bad name")
	}
}
