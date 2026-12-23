package config

import (
	"errors"
	"net/url"
	"strings"
)

// Why an address has no key. None shows any part of it, nor Go's parse error,
// which quotes it: either may hold a password or token.
var (
	errRemoteUnreadable = errors.New("the origin remote cannot be read as a URL; " +
		"percent-encode any special character in its user name or password")
	errRemoteUnclear = errors.New(`the origin remote is unclear: it has an "@" after its host, or a "?" in its path, ` +
		"so what stands there may be a password or token; percent-encode any special character " +
		`in its user name or password ("@" as %40), and check that it has its scheme, such as https://`)
	errRemoteNoKey = errors.New("the origin remote has no repo key: it names no host and path")
)

// RepoKey normalises a remote URL to host/path, the key of the repository's
// section in the global file. ssh, scp-like, git and https forms of one
// remote give the same key: the user, the port, a trailing slash and a
// ".git" suffix are dropped, and the host is lower-cased. A local path has
// no repo key and is an error, as is an unclear address.
func RepoKey(remote string) (string, error) {
	remote = strings.TrimSpace(remote)
	if atAfterHost(remote) {
		return "", errRemoteUnclear
	}
	key, err := splitRemote(remote)
	switch {
	case err != nil:
		return "", err
	case key == "":
		return "", errRemoteNoKey
	case strings.Contains(key, "?"):
		return "", errRemoteUnclear
	}
	return key, nil
}

// atAfterHost reports an "@" after the host. A password stands before an "@",
// so one there means the address was cut inside it.
func atAfterHost(remote string) bool {
	if _, rest, ok := strings.Cut(remote, "://"); ok {
		i := strings.IndexAny(rest, "/?#")
		return i >= 0 && strings.Contains(rest[i:], "@")
	}
	_, rest, ok := strings.Cut(remote, ":")
	return ok && strings.Contains(rest, "@")
}

// splitRemote is host/path of a trimmed address, "" when it names none. For an
// unclear address it can hold a secret: it is the name rig used until now.
func splitRemote(remote string) (string, error) {
	var host, path string
	if strings.Contains(remote, "://") {
		u, err := url.Parse(remote)
		if err != nil {
			return "", errRemoteUnreadable
		}
		host, path = u.Hostname(), u.Path
	} else {
		// scp-like: [user@]host:path. A slash before the colon means a path.
		h, p, ok := strings.Cut(remote, ":")
		if ok && !strings.ContainsAny(h, `/\`) {
			if i := strings.LastIndex(h, "@"); i >= 0 {
				h = h[i+1:]
			}
			if len(h) >= 2 { // not a Windows drive letter, C:\repo
				host, path = h, p
			}
		}
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	path = strings.Trim(path, "/")
	if host == "" || path == "" {
		return "", nil
	}
	return strings.ToLower(host) + "/" + path, nil
}
