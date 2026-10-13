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
