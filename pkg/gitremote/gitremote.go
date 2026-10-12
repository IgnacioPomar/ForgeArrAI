// Package gitremote normalizes git remote URLs into repository keys and
// strips credentials from them. Runner and server share it, so both compute
// the same key for the same repository.
package gitremote

import (
	"net/url"
	"path"
	"regexp"
	"strings"
)

// scpLike matches the scp-like form "[user@]host:path" (no scheme).
var scpLike = regexp.MustCompile(`^(?:([^@/:]+)@)?([^@/:]+):(.*)$`)

// userinfo matches the "user[:password]@" part of a URL with a scheme; it
// is the fallback when the URL does not parse.
var userinfo = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9+.-]*://)[^/@]*@`)

// Sanitize removes credentials from a remote URL before it is sent or
// logged. http(s) URLs lose the whole userinfo (tokens are often passed as
// the user name); other schemes keep the user name (git@ of ssh) and lose
// the password. scp-like and local remotes have no credentials to remove.
func Sanitize(raw string) string {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return userinfo.ReplaceAllString(raw, "$1")
	}
	if u.User == nil {
		return raw
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		u.User = nil
	default:
		if _, has := u.User.Password(); has {
			u.User = url.User(u.User.Username())
		} else {
			return raw
		}
	}
	return u.String()
}

// split returns the host (without port) and the repository path of a remote.
// Local remotes (file:// or plain paths) have no host.
func split(raw string) (host, p string) {
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", ""
		}
		if strings.EqualFold(u.Scheme, "file") {
			return "", u.Path
		}
		return u.Hostname(), u.Path
	}
	// A Windows drive letter ("C:\repo") is a path, not host "C".
	if m := scpLike.FindStringSubmatch(raw); m != nil && len(m[2]) > 1 && !strings.HasPrefix(raw, "/") {
		return m[2], m[3]
	}
	return "", raw
}

func trimRepoPath(p string) string {
	p = strings.Trim(p, "/")
	p = strings.TrimSuffix(p, ".git")
	return strings.Trim(p, "/")
}

// Key returns the repository key "host/owner/repo" of a remote: lower case,
// without scheme, user, port or ".git". Local remotes give "file:///path".
// It returns "" when the remote names no repository.
//
//	git@github.com:Org/Repo.git           → github.com/org/repo
//	https://github.com/org/repo           → github.com/org/repo
//	ssh://git@github.com:22/org/repo.git  → github.com/org/repo
func Key(raw string) string {
	host, p := split(raw)
	p = trimRepoPath(p)
	if p == "" {
		return ""
	}
	if host == "" {
		return "file:///" + strings.ToLower(path.Clean(p))
	}
	return strings.ToLower(host + "/" + p)
}

// ProjectName returns the last segment of the remote path without ".git",
// keeping its case; "" if there is none.
func ProjectName(raw string) string {
	_, p := split(raw)
	p = trimRepoPath(strings.ReplaceAll(p, "\\", "/"))
	if p == "" {
		return ""
	}
	return path.Base(p)
}
