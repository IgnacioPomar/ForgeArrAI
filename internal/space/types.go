// Package space manages the work notebooks ("cuadernos"): a tree of spaces
// of any depth, their repositories by role and their free tags.
package space

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"dor/pkg/contracts"
)

// PersonalID is the root notebook created by the migration.
const PersonalID = "01900000-0000-7000-8000-000000000001"

// Types in display order, with the labels shown by the UI.
var Types = []contracts.SpaceTypeInfo{
	{Value: "personal", Label: "Personal", Description: "Ámbito personal"},
	{Value: "company", Label: "Empresa", Description: "Empresa propia o empleadora"},
	{Value: "client", Label: "Cliente", Description: "Cliente para el que se trabaja"},
	{Value: "department", Label: "Departamento", Description: "Departamento o área"},
	{Value: "team", Label: "Equipo", Description: "Equipo"},
	{Value: "portfolio", Label: "Portfolio", Description: "Programa o conjunto de productos o proyectos"},
	{Value: "product", Label: "Producto", Description: "Producto con ciclo de vida propio"},
	{Value: "project", Label: "Proyecto", Description: "Proyecto con objetivo y fin acotados"},
	{Value: "service", Label: "Servicio", Description: "Aplicación o servicio desplegable"},
	{Value: "library", Label: "Librería", Description: "Librería, SDK o paquete"},
	{Value: "documentation", Label: "Documentación", Description: "Manuales o documentación"},
	{Value: "research", Label: "Investigación", Description: "Investigación o prueba de concepto"},
	{Value: "operations", Label: "Operaciones", Description: "Infraestructura, operación, soporte"},
	{Value: "sandbox", Label: "Sandbox", Description: "Experimentos o borradores"},
	{Value: "other", Label: "Otro", Description: "Comodín"},
}

// Root and Any are the special entries of SuggestedParents: the top level
// and every parent type (the top level included).
const (
	Root = ""
	Any  = "*"
)

// SuggestedParents maps each type to the parent types it fits under. It
// only produces warnings: the database and the service accept any nesting.
var SuggestedParents = map[string][]string{
	"personal":      {Root},
	"company":       {Root, "personal"},
	"client":        {"company", "personal"},
	"department":    {"company", "client"},
	"team":          {"company", "department"},
	"portfolio":     {"company", "department", "client"},
	"product":       {"portfolio", "company", "client"},
	"project":       {Any},
	"service":       {"product", "project"},
	"library":       {"product", "project", "company", "personal"},
	"documentation": {"product", "project"},
	"research":      {Any},
	"operations":    {"company", "product"},
	"sandbox":       {Any},
	"other":         {Any},
}

var (
	Statuses = []string{contracts.SpaceActive, contracts.SpacePaused, contracts.SpaceArchived}
	Roles    = []string{contracts.RepoSource, contracts.RepoDocs, contracts.RepoSpecs, contracts.RepoInfra, contracts.RepoDesign, contracts.RepoOther}
)

// Meta is the description of the enums served to the UI.
func Meta() contracts.SpaceTypesMeta {
	types := make([]contracts.SpaceTypeInfo, len(Types))
	for i, t := range Types {
		for _, p := range SuggestedParents[t.Value] {
			switch p {
			case Any:
				t.AnyParent, t.Root = true, true
			case Root:
				t.Root = true
			default:
				t.SuggestedParents = append(t.SuggestedParents, p)
			}
		}
		if t.SuggestedParents == nil {
			t.SuggestedParents = []string{}
		}
		types[i] = t
	}
	return contracts.SpaceTypesMeta{Types: types, Statuses: Statuses, RepositoryRoles: Roles}
}

func validType(t string) bool {
	_, ok := SuggestedParents[t]
	return ok
}

func typeLabel(t string) string {
	for _, info := range Types {
		if info.Value == t {
			return info.Label
		}
	}
	return t
}

// NestingWarning explains why a space of type child does not usually go
// under a parent of type parent (Root for the top level), or returns "" when
// the nesting is a suggested one.
func NestingWarning(child, parent string) string {
	suggested := SuggestedParents[child]
	if slices.Contains(suggested, Any) || slices.Contains(suggested, parent) {
		return ""
	}
	var names []string
	for _, p := range suggested {
		if p == Root {
			names = append(names, "la raíz")
		} else {
			names = append(names, typeLabel(p))
		}
	}
	where := "la raíz"
	if parent != Root {
		where = "un cuaderno de tipo " + typeLabel(parent)
	}
	return fmt.Sprintf("Un cuaderno de tipo %s no suele ir en %s (sugerido: %s)", typeLabel(child), where, strings.Join(names, ", "))
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Slugify derives a URL-friendly slug: lowercase ASCII words joined by "-".
func Slugify(s string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(strings.ToLower(s)) {
		if unicode.Is(unicode.Mn, r) {
			continue // accents
		}
		b.WriteRune(r)
	}
	return strings.Trim(nonSlug.ReplaceAllString(b.String(), "-"), "-")
}

var scpLike = regexp.MustCompile(`^([A-Za-z0-9._-]+@)?[A-Za-z0-9.-]+:[^/\\][^\s]*$`)

// CheckRepositoryURL accepts git URLs over https and ssh (also the
// scp-like user@host:path form) and file:// for local repositories. URLs
// carrying credentials are rejected: they belong in a secret store.
func CheckRepositoryURL(raw string) error {
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return fmt.Errorf("the repository URL is empty or has blanks")
	}
	if !strings.Contains(raw, "://") {
		if !scpLike.MatchString(raw) {
			return fmt.Errorf("unsupported repository URL %q: use https://, ssh://, user@host:path or file://", raw)
		}
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid repository URL: %v", err)
	}
	switch u.Scheme {
	case "https":
		if u.User != nil {
			return fmt.Errorf("the repository URL carries credentials: keep them in a secret store")
		}
	case "ssh", "git+ssh":
		if _, hasPassword := u.User.Password(); hasPassword {
			return fmt.Errorf("the repository URL carries credentials: keep them in a secret store")
		}
	case "file":
		if u.User != nil {
			return fmt.Errorf("the repository URL carries credentials: keep them in a secret store")
		}
		return nil
	default:
		return fmt.Errorf("unsupported repository URL scheme %q: use https, ssh or file", u.Scheme)
	}
	if u.Host == "" {
		return fmt.Errorf("the repository URL has no host")
	}
	return nil
}
