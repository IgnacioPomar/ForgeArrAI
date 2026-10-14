package contracts

import "time"

// Work notebooks ("cuadernos" in the UI, spaces in the code): a tree of any
// depth. Every idea belongs to one.

// Space statuses.
const (
	SpaceActive   = "active"
	SpacePaused   = "paused"
	SpaceArchived = "archived"
)

// Repository roles of a space. The runner works on the primary source
// repository of the space; docs and specs are passed as context.
const (
	RepoSource = "source"
	RepoDocs   = "docs"
	RepoSpecs  = "specs"
	RepoInfra  = "infra"
	RepoDesign = "design"
	RepoOther  = "other"
)

type SpaceView struct {
	ID          string    `json:"id"`
	ParentID    *string   `json:"parent_id"`
	Type        string    `json:"type"`
	Name        string    `json:"name"`
	Slug        string    `json:"slug"`
	Description string    `json:"description,omitempty"`
	Status      string    `json:"status"`
	Color       string    `json:"color,omitempty"`
	Icon        string    `json:"icon,omitempty"`
	Tags        []TagView `json:"tags"`
	ChildCount  int       `json:"child_count"`
	// HasPrimarySource tells whether the space can run tasks that need code.
	HasPrimarySource bool `json:"has_primary_source"`
	// DefaultRisk is the risk the notebook sets for its tasks (low|medium|high),
	// empty when it sets none; children inherit the closest one.
	DefaultRisk string    `json:"default_risk,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	// Depth is relative to the root of the listing (tree and descendant
	// listings only).
	Depth int `json:"depth,omitempty"`
	// Children is filled in tree listings.
	Children []SpaceView `json:"children,omitempty"`
}

// SpaceDetail is one space with its breadcrumb, repositories and children.
// Warnings, set by create, update and move, explain a nesting that is not
// the suggested one; the operation was applied anyway.
type SpaceDetail struct {
	SpaceView
	Ancestors    []SpaceRef            `json:"ancestors"`
	Repositories []SpaceRepositoryView `json:"repositories"`
	Children     []SpaceView           `json:"children"`
	Warnings     []string              `json:"warnings,omitempty"`
}

// SpaceRef is a breadcrumb entry.
type SpaceRef struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

type CreateSpaceRequest struct {
	ParentID    *string `json:"parent_id,omitempty"`
	Type        string  `json:"type"`
	Name        string  `json:"name"`
	Slug        string  `json:"slug,omitempty"` // default: derived from name
	Description string  `json:"description,omitempty"`
	Status      string  `json:"status,omitempty"` // default active
	Color       string  `json:"color,omitempty"`
	Icon        string  `json:"icon,omitempty"`
}

// UpdateSpaceRequest changes the given fields. The parent changes with
// MoveSpaceRequest.
type UpdateSpaceRequest struct {
	Type        *string `json:"type,omitempty"`
	Name        *string `json:"name,omitempty"`
	Slug        *string `json:"slug,omitempty"`
	Description *string `json:"description,omitempty"`
	Status      *string `json:"status,omitempty"`
	Color       *string `json:"color,omitempty"`
	Icon        *string `json:"icon,omitempty"`
	// DefaultRisk sets the default risk; an empty string clears it.
	DefaultRisk *string `json:"default_risk,omitempty"`
}

// MoveSpaceRequest moves a space under ParentID, or to the root when null.
type MoveSpaceRequest struct {
	ParentID *string `json:"parent_id"`
}

// ArchiveSpaceRequest archives a space and, with Cascade, its descendants.
type ArchiveSpaceRequest struct {
	Cascade bool `json:"cascade,omitempty"`
}

type SpaceRepositoryView struct {
	ID            string `json:"id"`
	SpaceID       string `json:"space_id"`
	Role          string `json:"role"`
	URL           string `json:"url"`
	DefaultBranch string `json:"default_branch"`
	IsPrimary     bool   `json:"is_primary"`
	Label         string `json:"label,omitempty"`
}

// AddRepositoryRequest adds a repository. The first one of a role becomes
// primary whatever IsPrimary says.
type AddRepositoryRequest struct {
	Role          string `json:"role"`
	URL           string `json:"url"`
	DefaultBranch string `json:"default_branch,omitempty"` // default main
	IsPrimary     bool   `json:"is_primary,omitempty"`
	Label         string `json:"label,omitempty"`
}

type UpdateRepositoryRequest struct {
	Role          *string `json:"role,omitempty"`
	URL           *string `json:"url,omitempty"`
	DefaultBranch *string `json:"default_branch,omitempty"`
	IsPrimary     *bool   `json:"is_primary,omitempty"`
	Label         *string `json:"label,omitempty"`
}

type TagView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Color     string    `json:"color,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type CreateTagRequest struct {
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
}

type UpdateTagRequest struct {
	Name  *string `json:"name,omitempty"`
	Color *string `json:"color,omitempty"`
}

// SpaceTypeInfo describes a value of the type enum. The suggested parents
// only produce warnings; any nesting is accepted.
type SpaceTypeInfo struct {
	Value       string `json:"value"`
	Label       string `json:"label"`
	Description string `json:"description"`
	// SuggestedParents are the parent types that fit; AnyParent means every
	// type does, and Root that the type fits at the top level.
	SuggestedParents []string `json:"suggested_parents"`
	AnyParent        bool     `json:"any_parent"`
	Root             bool     `json:"root"`
}

// SpaceTypesMeta is served by GET /api/v1/meta/space-types.
type SpaceTypesMeta struct {
	Types           []SpaceTypeInfo `json:"types"`
	Statuses        []string        `json:"statuses"`
	RepositoryRoles []string        `json:"repository_roles"`
}
