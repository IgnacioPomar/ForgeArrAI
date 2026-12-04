// Package version holds the rules that decide whether a runner may work with a
// server, based on the version strings built into both binaries.
//
// A version has the form MAJOR.MINOR.YYYYMMDD[-SNAPSHOT]+<sha8> (see
// scripts/deploy/version.sh). Only MAJOR matters for compatibility: an
// incompatible change between runner and server must raise MAJOR in VERSION.
// A binary built without a version (for example "dev" under go run) has no
// major and is not versioned.
package version

import (
	"errors"
	"regexp"
	"strconv"
)

// ErrIncompatible means the runner cannot work with the server.
var ErrIncompatible = errors.New("runner incompatible with server")

// ErrUpdateRequired means the runner must update itself to the server's version
// before it can take work.
var ErrUpdateRequired = errors.New("runner must update to the server version")

var versioned = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.[0-9]{8}(-SNAPSHOT)?\+([0-9a-f]{8}|nogit)$`)

// Parse returns the major version of s. ok is false when s has no usable major:
// either s is not a version of the form above ("dev", for instance), or its
// major does not fit in an int. In both cases major is 0. Admit tells the two
// apart by matching the shape.
func Parse(s string) (major int, ok bool) {
	m := versioned.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	major, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return major, true
}

// Admit decides whether a runner at version runner may work with a server at
// version server.
//
// A server that is not a versioned string at all (dev, for instance) admits
// every runner. A server that has the versioned shape is versioned even when its
// major does not fit in an int: no runner can match it, so it rejects every
// runner with ErrIncompatible. This fail-closed rule is confirmed by the plan
// owner: the spec's "sin mayor admite todo" applies only to dev-like servers,
// not to a versioned server whose major is out of range.
//
// A versioned server rejects runners without a usable major or with another
// one (ErrIncompatible). When autoUpdate is set, a runner of the same major but
// a different version must update itself first (ErrUpdateRequired).
func Admit(server, runner string, autoUpdate bool) error {
	serverMajor, ok := Parse(server)
	if !ok {
		// A version that has the shape but no usable major (one that does not
		// fit in an int) is a versioned server nothing can match, not a dev one.
		if Versioned(server) {
			return ErrIncompatible
		}
		return nil
	}
	runnerMajor, ok := Parse(runner)
	if !ok || runnerMajor != serverMajor {
		return ErrIncompatible
	}
	if autoUpdate && runner != server {
		return ErrUpdateRequired
	}
	return nil
}

// Versioned reports whether s has the form of a version, even one whose major
// is unusable. It is false for "dev" and any other unversioned build.
func Versioned(s string) bool { return versioned.MatchString(s) }
