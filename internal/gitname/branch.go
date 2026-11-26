// Package gitname derives git branch names from free text.
package gitname

import (
	"strings"
	"time"

	"dor/internal/slug"
)

// MaxSlugLen is the longest slug kept before the date is appended.
const MaxSlugLen = 40

// Prefix of the branches of the tasks.
const Prefix = "forge/"

// Slug turns s into lowercase ASCII words joined by "_".
func Slug(s string) string { return slug.Make(s, "_") }

// BranchName is "forge/" + the slug of base. A slug longer than MaxSlugLen
// is cut at the last word boundary within the limit (or in the middle of a
// word when there is none) and suffixed with "_yyyymmdd". It returns "" when
// base has no slug.
func BranchName(base string, date time.Time) string {
	s := Slug(base)
	if s == "" {
		return ""
	}
	if len(s) > MaxSlugLen {
		cut := s[:MaxSlugLen]
		if i := strings.LastIndexByte(cut, '_'); i > 0 {
			cut = cut[:i]
		}
		s = strings.TrimRight(cut, "_") + "_" + date.Format("20060102")
	}
	return Prefix + s
}

// MaxLen is the longest branch name accepted.
const MaxLen = 100

// Valid reports whether name is a safe branch name, after the rules of git
// check-ref-format: no blanks or control characters, none of ~^:?*[\, no
// "..", "@{" or "//", no leading "-", no component starting with "." or
// ending with ".lock", and no trailing "/" or ".".
func Valid(name string) bool {
	if name == "" || len(name) > MaxLen || name == "@" {
		return false
	}
	if strings.ContainsAny(name, " \t\r\n~^:?*[\\") || strings.Contains(name, "..") ||
		strings.Contains(name, "@{") || strings.Contains(name, "//") {
		return false
	}
	if strings.HasPrefix(name, "-") || strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	for _, part := range strings.Split(name, "/") {
		if strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

// StoryBranchName is the branch of an idea: "forge/" + the slug of its title
// (or of the proposed branch), cut and dated like BranchName.
func StoryBranchName(title string, date time.Time) string {
	return BranchName(title, date)
}

// AgentBranchName is the branch of a unit: "agent_" + the UTC instant it was
// created at, as yyyymmddThhmmss. Two units created in the same second get
// a numeric suffix from the caller.
func AgentBranchName(at time.Time) string {
	return "agent_" + at.UTC().Format("20060102T150405")
}

// TaskBranchSep joins the branch of a story and the id of a Task with
// Subtasks in the branch of the Task. It cannot be "/": git does not keep
// refs/heads/forge/<slug> and refs/heads/forge/<slug>/task-<id> together.
const TaskBranchSep = "-task-"

// TaskBranchName is the branch a Task with Subtasks accumulates the squash of
// its Subtasks in: the branch of its story, TaskBranchSep and the slug of the
// task id (cut at MaxSlugLen). It returns "" when the result is not a valid
// branch name.
func TaskBranchName(storyBranch, taskID string) string {
	s := Slug(taskID)
	if len(s) > MaxSlugLen {
		s = strings.TrimRight(s[:MaxSlugLen], "_")
	}
	if s == "" || !Valid(storyBranch) {
		return ""
	}
	name := storyBranch + TaskBranchSep + s
	if !Valid(name) {
		return ""
	}
	return name
}

// IntegrationRef is the full ref of the candidate branch of an integration
// operation: refs/heads/forge/integrations/<op>. It returns "" when op cannot
// be a single component of a branch name.
func IntegrationRef(op string) string {
	if !component(op) || !Valid(IntegrationPrefix+op) {
		return ""
	}
	return "refs/heads/" + IntegrationPrefix + op
}

// IntegrationPrefix is the prefix of the candidate branches of integrations.
const IntegrationPrefix = Prefix + "integrations/"

// HiddenPrefix is the namespace of the references the platform keeps out of
// the branches, so that git gc and the branch lists do not show them.
const HiddenPrefix = "refs/forge/"

// StoryTaskRef keeps the tip of a task after its branch is removed:
// refs/forge/stories/<story>/tasks/<op>. It returns "" when an id is not a
// single component of a ref name.
func StoryTaskRef(story, op string) string {
	if !component(story) || !component(op) {
		return ""
	}
	return HiddenPrefix + "stories/" + story + "/tasks/" + op
}

// LegacyStoryTaskRef is the reference the tip of a unit was kept in before
// the agile vocabulary: refs/forge/ideas/<idea>/units/<op>. Nothing creates
// it any more (a runner without agile-v1 is given it by the server); cleanup
// and reconciliation still recognise it.
func LegacyStoryTaskRef(story, op string) string {
	if !component(story) || !component(op) {
		return ""
	}
	return HiddenPrefix + "ideas/" + story + "/units/" + op
}

// StoryRefPrefixes are the namespaces under which the references of a story
// live, the current one first and then the old one: refs/forge/stories/<story>/
// and refs/forge/ideas/<story>/.
func StoryRefPrefixes(story string) []string {
	if !component(story) {
		return nil
	}
	return []string{HiddenPrefix + "stories/" + story + "/", HiddenPrefix + "ideas/" + story + "/"}
}

// AbandonedRef keeps a head discarded from a task:
// refs/forge/abandoned/<task>/<sha>. It returns "" when an id is not a
// single component of a ref name.
func AbandonedRef(execution, sha string) string {
	if !component(execution) || !component(sha) {
		return ""
	}
	return HiddenPrefix + "abandoned/" + execution + "/" + sha
}

// component reports whether s can be one component of a ref name: non-empty,
// without "/" and accepted by Valid.
func component(s string) bool {
	return s != "" && !strings.Contains(s, "/") && Valid(s)
}
