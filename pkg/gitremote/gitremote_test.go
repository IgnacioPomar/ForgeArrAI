package gitremote

import (
	"strings"
	"testing"
)

func TestKey(t *testing.T) {
	cases := map[string]string{
		"git@github.com:Org/Repo.git":                     "github.com/org/repo",
		"https://github.com/org/repo":                     "github.com/org/repo",
		"https://github.com/org/repo/":                    "github.com/org/repo",
		"https://github.com/Org/Repo.git":                 "github.com/org/repo",
		"ssh://git@github.com:22/org/repo.git":            "github.com/org/repo",
		"ssh://git@github.com/org/repo":                   "github.com/org/repo",
		"https://user:ghp_secret@github.com/org/repo.git": "github.com/org/repo",
		"https://ghp_secret@GitHub.com/org/repo":          "github.com/org/repo",
		"http://gitea.lan:3000/team/sub/proj.git":         "gitea.lan/team/sub/proj",
		"github.com:org/repo":                             "github.com/org/repo",
		"file:///srv/git/Repo.git":                        "file:///srv/git/repo",
		"/srv/git/repo.git":                               "file:///srv/git/repo",
		"":                                                "",
		"https://github.com/":                             "",
	}
	for in, want := range cases {
		if got := Key(in); got != want {
			t.Errorf("Key(%q) = %q, want %q", in, got, want)
		}
	}
}

// The three spellings of the same repository share one key.
func TestKeyEquivalentForms(t *testing.T) {
	forms := []string{"git@github.com:Org/Repo.git", "https://github.com/org/repo", "ssh://git@github.com:22/org/repo.git"}
	for _, f := range forms {
		if Key(f) != "github.com/org/repo" {
			t.Fatalf("Key(%q) = %q", f, Key(f))
		}
	}
}

func TestSanitizeRemovesTokens(t *testing.T) {
	cases := map[string]string{
		"https://user:ghp_secret@github.com/org/repo.git": "https://github.com/org/repo.git",
		"https://ghp_secret@github.com/org/repo.git":      "https://github.com/org/repo.git",
		"https://oauth2:glpat-secret@gitlab.com/g/p.git":  "https://gitlab.com/g/p.git",
		"http://x-access-token:secret@gitea.lan:3000/a/b": "http://gitea.lan:3000/a/b",
		"ssh://git:secret@github.com:22/org/repo.git":     "ssh://git@github.com:22/org/repo.git",
		"ssh://git@github.com:22/org/repo.git":            "ssh://git@github.com:22/org/repo.git",
		"git@github.com:Org/Repo.git":                     "git@github.com:Org/Repo.git",
		"https://github.com/org/repo":                     "https://github.com/org/repo",
		"/srv/git/repo":                                   "/srv/git/repo",
		"https://user:p%zzsecret@github.com/org/repo.git": "https://github.com/org/repo.git", // does not parse
	}
	for in, want := range cases {
		got := Sanitize(in)
		if got != want {
			t.Errorf("Sanitize(%q) = %q, want %q", in, got, want)
		}
		if strings.Contains(got, "secret") {
			t.Errorf("Sanitize(%q) leaks the credential: %q", in, got)
		}
	}
}

func TestProjectName(t *testing.T) {
	cases := map[string]string{
		"git@github.com:Org/Repo.git":          "Repo",
		"https://github.com/org/foo":           "foo",
		"ssh://git@github.com:22/org/bar.git/": "bar",
		"/srv/git/baz.git":                     "baz",
		"":                                     "",
	}
	for in, want := range cases {
		if got := ProjectName(in); got != want {
			t.Errorf("ProjectName(%q) = %q, want %q", in, got, want)
		}
	}
}
