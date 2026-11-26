package gitname

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

var day = time.Date(2026, 10, 13, 9, 0, 0, 0, time.UTC)

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{
		"Mejora de nombres de rama":   "mejora_de_nombres_de_rama",
		"Añadir acción ÚNICA":         "anadir_accion_unica",
		"cohete 🚀 y 漢字 fin":           "cohete_y_fin",
		"  ¿¡signos!?   y  espacios ": "signos_y_espacios",
		"a--b__c":                     "a_b_c",
		"":                            "",
		"¿¡!?":                        "",
	} {
		assert.Equal(t, want, Slug(in), in)
	}
}

func TestBranchName(t *testing.T) {
	s40 := strings.Repeat("a", 40)
	s41 := strings.Repeat("a", 41)
	for in, want := range map[string]string{
		"Mejora de nombres de rama": "forge/mejora_de_nombres_de_rama",
		"Añadir exportación CSV al informe de costes por cuaderno y por runner": "forge/anadir_exportacion_csv_al_informe_de_20261013",
		s40:          "forge/" + s40,
		s41:          "forge/" + s40 + "_20261013",
		"abc " + s41: "forge/abc_20261013",
		"abcdefghij_klmnopqrst_uvwxyzabcd_efghij_k": "forge/abcdefghij_klmnopqrst_uvwxyzabcd_efghij_20261013",
		"":     "",
		"¿¡!?": "",
	} {
		assert.Equal(t, want, BranchName(in, day), in)
	}
	// Exactly 40 with a word boundary right after the limit.
	assert.Equal(t, "forge/"+s40+"_20261013", BranchName(s40+"_b", day))
}

func TestValid(t *testing.T) {
	for _, ok := range []string{"forge/T-1a2b3c4d", "forge/mejora_de_nombres_de_rama", "forge/x_2", "main"} {
		assert.True(t, Valid(ok), ok)
	}
	for _, bad := range []string{"", "-x", "a b", "a..b", "a~b", "a^b", "a:b", "a?b", "a*b", "a[b", `a\b`,
		"x.lock", "forge/x.lock", "x/", "x.", "forge/.x", "a//b", "a@{b", "@", strings.Repeat("a", 101)} {
		assert.False(t, Valid(bad), bad)
	}
	for _, in := range []string{"Mejora de nombres de rama", "Añadir exportación CSV al informe de costes por cuaderno y por runner",
		strings.Repeat("palabra ", 30), "🚀 x", strings.Repeat("z", 200)} {
		name := BranchName(in, day)
		assert.True(t, Valid(name), name)
	}
}

func TestStoryBranchNameIsTheBranchNameOfTheTitle(t *testing.T) {
	assert.Equal(t, BranchName("Mejora de nombres de rama", day), StoryBranchName("Mejora de nombres de rama", day))
	assert.Equal(t, "forge/mejora_de_nombres_de_rama", StoryBranchName("Mejora de nombres de rama", day))
	assert.Equal(t, "", StoryBranchName("¿¡!?", day))
}

func TestAgentBranchNameIsTheUTCInstant(t *testing.T) {
	madrid := time.FixedZone("CEST", 2*60*60)
	at := time.Date(2026, 10, 15, 9, 18, 30, 0, madrid)
	assert.Equal(t, "agent_20261015T071830", AgentBranchName(at))
	assert.Equal(t, "agent_20261015T071830", AgentBranchName(at.UTC()))
	assert.True(t, Valid(AgentBranchName(at)))
}

func TestIntegrationRef(t *testing.T) {
	assert.Equal(t, "refs/heads/forge/integrations/op_01", IntegrationRef("op_01"))
	for _, bad := range []string{"", "a/b", "..", "x.lock", "a b", "-x"} {
		assert.Empty(t, IntegrationRef(bad), bad)
	}
}

func TestHiddenRefs(t *testing.T) {
	assert.Equal(t, "refs/forge/stories/I-1/tasks/U-2", StoryTaskRef("I-1", "U-2"))
	assert.Equal(t, "refs/forge/ideas/I-1/units/U-2", LegacyStoryTaskRef("I-1", "U-2"))
	assert.Equal(t, []string{"refs/forge/stories/I-1/", "refs/forge/ideas/I-1/"}, StoryRefPrefixes("I-1"))
	assert.Equal(t, "refs/forge/abandoned/T-1/0123abcd", AbandonedRef("T-1", "0123abcd"))
	for _, bad := range []string{"", "a/b", ".x", "x.lock", "a b"} {
		assert.Empty(t, StoryTaskRef(bad, "U-2"), bad)
		assert.Empty(t, StoryTaskRef("I-1", bad), bad)
		assert.Empty(t, LegacyStoryTaskRef(bad, "U-2"), bad)
		assert.Empty(t, StoryRefPrefixes(bad), bad)
		assert.Empty(t, AbandonedRef(bad, "0123abcd"), bad)
		assert.Empty(t, AbandonedRef("T-1", bad), bad)
	}
	for _, ref := range []string{StoryTaskRef("I-1", "U-2"), LegacyStoryTaskRef("I-1", "U-2"), AbandonedRef("T-1", "0123abcd")} {
		assert.True(t, strings.HasPrefix(ref, HiddenPrefix), ref)
	}
}

func TestTaskBranchName(t *testing.T) {
	for _, c := range []struct{ story, task, want string }{
		{"forge/mi_historia", "T-3", "forge/mi_historia-task-t_3"},
		{"forge/mi_historia", "Añadir API", "forge/mi_historia-task-anadir_api"},
		{"forge/mi_historia", "", ""},
		{"forge/mi_historia", "¿¡!?", ""},
		{"forge/a b", "t1", ""},
		{"", "t1", ""},
		{"forge/" + strings.Repeat("a", 90), "t1", ""},
	} {
		assert.Equal(t, c.want, TaskBranchName(c.story, c.task), c.story+" "+c.task)
	}
	long := TaskBranchName("forge/x", strings.Repeat("ab ", 30))
	assert.LessOrEqual(t, len(long), len("forge/x")+len(TaskBranchSep)+MaxSlugLen)
	assert.True(t, Valid(long))
}
