package workflowdef

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"sort"
	"strings"
)

// Delivery profiles (schema v3 and v4). The set is closed and versioned in
// code: a definition names one and the engine knows what it demands.
const (
	PolicyDevelopment       = "development"
	PolicyDevelopmentSystem = "development_system"
	// PolicyUntested is a deliberate delivery without tests.
	PolicyUntested = "untested"
	// PolicyLegacy is only derived (v2 flows, the built-in flow); it cannot
	// be published.
	PolicyLegacy = "legacy"
)

// PolicyVersion is part of ConfigHash: changing what a profile demands
// invalidates the evidence produced under the old one.
const PolicyVersion = 1

// Types of quality check.
const (
	CheckUnit         = "unit"
	CheckSystem       = "system"
	CheckMutation     = "mutation"
	CheckReview       = "review"
	CheckArchitecture = "architecture"
)

// Scopes of a check: per unit of the plan, or once on the final delivery.
const (
	ScopeUnit  = "unit"
	ScopeFinal = "final"
	// ScopeIntegration is not declared: it holds the evidence of the checks
	// run again on the candidate of an integration that rebased the
	// delivery (see IntegrationRequirements).
	ScopeIntegration = "integration"
	// ScopePublish is not declared either: it holds the evidence of the
	// checks of the publish_unit gate, run on the squashed candidate of a
	// unit before it is published into the idea branch (schema v4).
	ScopePublish = "publish"
)

var (
	CheckTypes  = []string{CheckUnit, CheckSystem, CheckMutation, CheckReview, CheckArchitecture}
	CheckScopes = []string{ScopeUnit, ScopeFinal}
)

// Profile lists the check types a policy requires, unconditionally, in each
// scope.
type Profile struct {
	Name        string
	Unit        []string
	Final       []string
	Publishable bool
}

var profiles = []Profile{
	{Name: PolicyDevelopment, Unit: []string{CheckUnit, CheckReview}, Publishable: true},
	{Name: PolicyDevelopmentSystem, Unit: []string{CheckUnit, CheckReview}, Final: []string{CheckSystem}, Publishable: true},
	{Name: PolicyUntested, Publishable: true},
	{Name: PolicyLegacy},
}

// ProfileFor returns the profile named name.
func ProfileFor(name string) (Profile, bool) {
	for _, p := range profiles {
		if p.Name == name {
			return p, true
		}
	}
	return Profile{}, false
}

// Policies lists the known profile names.
func Policies() []string {
	out := make([]string, len(profiles))
	for i, p := range profiles {
		out[i] = p.Name
	}
	return out
}

// Required returns the types a scope demands.
func (p Profile) Required(scope string) []string {
	if scope == ScopeFinal {
		return p.Final
	}
	return p.Unit
}

// ConfigHash identifies the configuration that produces a check: the
// declaration, the step that runs it, its tool or pinned prompt and the
// profile. Evidence is current only for the hash it was produced under.
// prompts maps "key@version" to the sha256 of the pinned prompt text. It is
// empty for a check that does not exist.
func ConfigHash(def Definition, checkID string, prompts map[string]string) string {
	view, ok := def.checkView(checkID)
	if !ok {
		return ""
	}
	step, _, _ := def.Step(view.StepID)
	canon := struct {
		PolicyVersion int
		Policy        string
		Check         CheckView
		Step          Step
		Tool          *ToolDef `json:",omitempty"`
		PromptSha     string   `json:",omitempty"`
	}{PolicyVersion: PolicyVersion, Policy: def.PolicyOf(), Check: view, Step: hashedStep(step)}
	if step.Kind == KindTool {
		if t, ok := def.Tools[step.Tool]; ok {
			canon.Tool = &t
		}
	}
	if step.Prompt != "" {
		canon.PromptSha = prompts[step.Prompt]
	}
	raw, _ := json.Marshal(canon) // fixed struct order, sorted map keys
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// CheckView is the uniform view of a quality check, declared (v3) or derived
// (v2).
type CheckView struct {
	ID           string
	Type         string
	Scope        string
	Required     bool
	RequiredWhen Predicate
	// StepID is the step that produces it; empty if none does.
	StepID string
}

// CheckDef is the declaration of a check in a v3 or v4 definition. Required
// is a pointer so that its absence is an error and not a silent false.
type CheckDef struct {
	Type         string    `json:"type"`
	Scope        string    `json:"scope"`
	Required     *bool     `json:"required"`
	RequiredWhen Predicate `json:"required_when,omitempty"`
}

// CheckViews returns the checks of the definition ordered by id. v3 and v4
// return what is declared. v2 (existing tasks only) derives them: a tool without
// Commit that reads go-test results or has on_fail is a unit check, required
// unless the step is optional. A tool that commits is never a check.
func (d Definition) CheckViews() []CheckView {
	var out []CheckView
	switch {
	case d.declaresChecks():
		producers := map[string]string{}
		for _, g := range d.stages() {
			for _, s := range g.steps {
				if s.Check != "" {
					producers[s.Check] = s.ID
				}
			}
		}
		for id, c := range d.Checks {
			out = append(out, CheckView{ID: id, Type: c.Type, Scope: c.Scope,
				Required: c.Required != nil && *c.Required, RequiredWhen: c.RequiredWhen, StepID: producers[id]})
		}
	case d.SchemaVersion == SchemaVersionWorkflow:
		for _, g := range d.stages() {
			for _, s := range g.steps {
				if s.Kind != KindTool {
					continue
				}
				t := d.Tools[s.Tool]
				if t.Commit || (s.OnFail == nil && t.Evaluator != evaluatorGoTestJSON) {
					continue
				}
				out = append(out, CheckView{ID: s.ID, Type: CheckUnit, Scope: g.name.Scope(), Required: !s.Optional, StepID: s.ID})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (d Definition) checkView(id string) (CheckView, bool) {
	for _, v := range d.CheckViews() {
		if v.ID == id {
			return v, true
		}
	}
	return CheckView{}, false
}

// PolicyOf is the delivery profile: the declared one in v3 and v4, legacy
// for v2, and empty for v1 (which has no delivery).
func (d Definition) PolicyOf() string {
	switch {
	case d.declaresChecks():
		return d.Policy
	case d.SchemaVersion == SchemaVersionWorkflow:
		return PolicyLegacy
	}
	return ""
}

// HasTests reports whether some required check is not a review.
func (d Definition) HasTests() bool {
	return slices.ContainsFunc(d.CheckViews(), func(v CheckView) bool {
		return v.Required && v.Type != CheckReview
	})
}

// UsesRisk tells whether the definition depends on the risk of the task: a
// step "when" or a check "required_when" of the form risk:<level>. Without a
// resolved risk such a flow cannot be evaluated.
func (d Definition) UsesRisk() bool {
	isRisk := func(p Predicate) bool {
		name, _, _ := strings.Cut(string(p), ":")
		return name == predRisk
	}
	for _, g := range d.stages() {
		for _, s := range g.steps {
			if isRisk(s.When) {
				return true
			}
		}
	}
	for _, c := range d.Checks {
		if isRisk(c.RequiredWhen) {
			return true
		}
	}
	return false
}

// hashedStep is the step as ConfigHash hashes it: with the names it had
// before schema 5 (kind publish_unit or finalize_idea, session and model
// "unit"). The evidence already recorded was produced under those hashes and
// stays current as long as the configuration is the same, so reading a
// definition with the new names must not change them.
func hashedStep(s Step) Step {
	switch s.Kind {
	case KindPublishTask:
		s.Kind = "publish_unit"
	case KindFinalizeStory:
		s.Kind = "finalize_idea"
	}
	if s.Session == SessionTask {
		s.Session = sessionTaskLegacy
	}
	if s.Model == ModelTask {
		s.Model = modelTaskLegacy
	}
	if len(s.ModelByComplexity) > 0 {
		m := make(map[string]string, len(s.ModelByComplexity))
		for k, v := range s.ModelByComplexity {
			if v == ModelTask {
				v = modelTaskLegacy
			}
			m[k] = v
		}
		s.ModelByComplexity = m
	}
	return s
}
