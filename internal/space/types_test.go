package space

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSlugify(t *testing.T) {
	for in, want := range map[string]string{
		"Empresa X":              "empresa-x",
		"  Investigación & I+D ": "investigacion-i-d",
		"Ñandú_2":                "nandu-2",
		"!!!":                    "",
	} {
		assert.Equal(t, want, Slugify(in), in)
	}
}

func TestNestingWarningOnlyForUnsuggestedParents(t *testing.T) {
	assert.Empty(t, NestingWarning("personal", Root))
	assert.Empty(t, NestingWarning("company", Root))
	assert.Empty(t, NestingWarning("company", "personal"))
	assert.Empty(t, NestingWarning("library", "product"))
	assert.Empty(t, NestingWarning("project", "library"), "project fits anywhere")
	assert.Empty(t, NestingWarning("sandbox", Root))
	assert.Contains(t, NestingWarning("company", "library"), "Empresa")
	assert.Contains(t, NestingWarning("service", Root), "la raíz")
	assert.NotEmpty(t, NestingWarning("personal", "company"))
}

func TestEverySuggestedParentIsAType(t *testing.T) {
	assert.Len(t, SuggestedParents, len(Types))
	for child, parents := range SuggestedParents {
		for _, p := range parents {
			if p != Root && p != Any {
				assert.True(t, validType(p), "%s suggests unknown parent %s", child, p)
			}
		}
	}
	m := Meta()
	assert.Len(t, m.Types, len(Types))
	for _, ti := range m.Types {
		if ti.Value == "project" {
			assert.True(t, ti.AnyParent)
			assert.True(t, ti.Root)
		}
		if ti.Value == "company" {
			assert.True(t, ti.Root)
			assert.Equal(t, []string{"personal"}, ti.SuggestedParents)
		}
	}
}

func TestCheckRepositoryURL(t *testing.T) {
	for _, ok := range []string{
		"https://github.com/acme/api.git",
		"ssh://git@github.com/acme/api.git",
		"git@github.com:acme/api.git",
		"file:///srv/git/api.git",
	} {
		assert.NoError(t, CheckRepositoryURL(ok), ok)
	}
	for _, bad := range []string{
		"",
		"https://user:secret@github.com/acme/api.git",
		"https://ghp_token@github.com/acme/api.git",
		"ssh://git:secret@github.com/acme/api.git",
		"ftp://example.com/repo",
		"http://github.com/acme/api.git",
		"not a url",
		"/srv/git/api.git",
	} {
		assert.Error(t, CheckRepositoryURL(bad), bad)
	}
}
