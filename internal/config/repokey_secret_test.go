package config

import (
	"strings"
	"testing"
)

const keyToken = "not-a-real-token"

func TestRepoKeySecretKeepsCommonKeys(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/o/r":                                    "github.com/o/r",
		"https://github.com/o/r.git":                                "github.com/o/r",
		"https://github.com:8443/o/r":                               "github.com/o/r",
		"https://git@github.com/o/r":                                "github.com/o/r",
		"https://" + keyToken + "@github.com/o/r":                   "github.com/o/r",
		"https://user:" + keyToken + "@github.com/o/r":              "github.com/o/r",
		"https://github.com/o/r?private_token=" + keyToken:          "github.com/o/r",
		"ssh://git@github.com:22/o/r.git":                           "github.com/o/r",
		"git@github.com:o/r.git":                                    "github.com/o/r",
		"github.com:o/r":                                            "github.com/o/r",
		"https://[2001:db8::1]:8443/o/r.git":                        "2001:db8::1/o/r",
		"ssh://git@[2001:db8::1]:22/o/r.git":                        "2001:db8::1/o/r",
		"git@[2001:db8::1]:o/r.git":                                 "[2001/db8::1]:o/r",
		"https://org@dev.azure.com/org/R%40D/_git/r":                "dev.azure.com/org/R@D/_git/r",
		"https://user:" + keyToken + "@x@github.com/o/r":            "github.com/o/r",
		"ssh://git@github.com/o/r":                                  "github.com/o/r",
		"git://github.com/o/r.git":                                  "github.com/o/r",
		"https://user:" + keyToken + "@GitHub.com:443/o/r.git/#top": "github.com/o/r",
	} {
		if got, err := RepoKey(in); err != nil || got != want {
			t.Errorf("RepoKey(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestRepoKeySecretUnclearHasNoKey(t *testing.T) {
	for _, in := range []string{
		"user:" + keyToken + "@host:path",
		"user:" + keyToken + "@host/path",
		keyToken + ":x-oauth-basic@github.com/o/r",
		"http://user:12/" + keyToken + "@host/r",
		"http://user:12/" + keyToken + "?z@host/r",
		"gitlab.com:443/o/r?private_token=" + keyToken,
		"host:/home/me@corp.example/r.git",
		"https://github.com/o%3Fx/r",
	} {
		if got, err := RepoKey(in); err == nil {
			t.Errorf("RepoKey(%q) = %q, want error", in, got)
		}
	}
}

// Every special character a password or lone token may hold, at each place.
func TestRepoKeySecretNeverShowsAPiece(t *testing.T) {
	const left, right = "qzxj", "vwkb"
	forms := []string{
		"http://fake:%s@h.example/o/r",
		"https://fake:%s@h.example/o/r",
		"ssh://fake:%s@h.example/o/r",
		"https://%s@h.example/o/r",
		"ssh://%s@h.example/o/r",
		"fake:%s@h.example:o/r",
		"fake:%s@h.example/o/r",
		"%s@h.example:o/r",
		"%s@h.example/o/r",
		"%s:x-oauth-basic@h.example/o/r",
	}
	for _, c := range []string{"@", ":", "/", "?", "#", "%", "^", "\n"} {
		for _, secret := range []string{c + left + right, left + c + right, left + right + c} {
			for _, form := range forms {
				in := strings.Replace(form, "%s", secret, 1)
				key, err := RepoKey(in)
				got := key
				if err != nil {
					got += " " + err.Error()
				}
				got = strings.ToLower(got)
				if strings.Contains(got, left) || strings.Contains(got, right) {
					t.Errorf("RepoKey(%q) shows the secret: %q", in, got)
				}
			}
		}
	}
}
