package forge

import (
	"context"
	"errors"
)

// ErrExists marks a create that found the thing already there (a branch with
// that name, an open MR for the same source branch).
var ErrExists = errors.New("already exists")

// ErrReviewersNotRequested marks a CreateMR whose merge request exists but
// whose reviewers could not be requested. CreateMR returns the MR next to it.
var ErrReviewersNotRequested = errors.New("reviewers not requested")

// IssueDraft is a new issue. Milestone and Weight are optional: the zero
// value leaves them unset, and a forge that does not license weight ignores
// it, so callers gate it on Caps.Weight.
type IssueDraft struct {
	Title       string
	Description string
	Labels      []string
	AssigneeIDs []int64
	MilestoneID int64
	Weight      *int
	// Task creates a task, the type a forge nests under an issue, instead of
	// an issue. It is only sent to a TaskWriter whose Tasks reports true.
	Task bool
}

// MRDraft is a new merge request. A Draft MR is created in the forge's draft
// state. Quick actions in Description (`/label ~x`, `/assign_reviewer @a`) are
// executed by the forge on create; callers that do not want them strip them
// first.
type MRDraft struct {
	Project     string
	Source      string
	Target      string
	Title       string // without any "Draft:" prefix
	Description string
	Draft       bool
	Labels      []string
	// Assignees are the users the MR is assigned to: GitLab takes them on
	// create (assignee_ids), GitHub right after it (the pull request's issue
	// assignees, by login).
	Assignees []User
	// CommitPrefix is the prefix for any commit the forge must create to open
	// the MR (GitHub's empty start commit); empty means none.
	CommitPrefix string
	// ReviewerIDs are the users asked to review, for forges that take
	// reviewers at create time (GitLab). Forges that do not ignore it.
	ReviewerIDs []int64
	// ReviewerTeam is a team asked to review as "org/team-slug", for forges
	// that request teams after the create (GitHub). Forges that do not ignore
	// it. The org must be the project's owner.
	ReviewerTeam string
}

// Branch is a created branch.
type Branch struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	SHA     string `json:"sha,omitempty"`
	WebURL  string `json:"web_url,omitempty"`
}

// IssueWriter is the Phase 3 write side of a forge: what Start work needs to
// create a child issue, link it, label it, branch and open the MR, plus the
// reads that make those writes idempotent. Drivers implement it next to Forge.
type IssueWriter interface {
	// DefaultBranch is the project's default branch.
	DefaultBranch(ctx context.Context, project string) (string, error)
	CreateIssue(ctx context.Context, project string, d IssueDraft) (Issue, error)
	// SetLabels adds and removes labels in one update. Removal is explicit
	// because "::" labels are not exclusive on every tier.
	SetLabels(ctx context.Context, ref Ref, add, remove []string) error
	// LinkIssues links a to b ("relates_to"); linking an existing pair is a
	// no-op.
	LinkIssues(ctx context.Context, a, b Ref, kind string) error
	// SetIteration moves the issue into an iteration. ErrUnavailable where
	// iterations are not licensed.
	SetIteration(ctx context.Context, ref Ref, iterationID int64) error
	// Branches lists branch names starting with prefix (all when empty).
	Branches(ctx context.Context, project, prefix string) ([]string, error)
	// CreateBranch creates name from the branch, tag or SHA from. ErrExists
	// when the branch is there already.
	CreateBranch(ctx context.Context, project, name, from string) (Branch, error)
	// CreateMR opens a merge request. ErrExists when an open MR already
	// covers the source branch.
	CreateMR(ctx context.Context, d MRDraft) (MR, error)
	// ReadFile returns a file at ref; ErrNotFound when it is missing.
	ReadFile(ctx context.Context, project, ref, path string) ([]byte, error)
	// ListFiles lists the file paths directly inside dir at ref; a missing
	// directory is empty, not an error.
	ListFiles(ctx context.Context, project, ref, dir string) ([]string, error)
}

// TaskWriter is a forge whose issues take tasks as children (GitLab work
// items): IssueDraft.Task creates one. Tasks reports whether this instance has
// them. A forge without tasks does not implement it.
type TaskWriter interface {
	Tasks() bool
}

// ReviewerGroupReader lists who is behind a reviewer group, on forges whose
// MRs take reviewers as users (GitLab). Forges that request a team by name
// (GitHub) do not implement it.
type ReviewerGroupReader interface {
	// ReviewerGroupMembers returns the group's active human members in a
	// stable order: its direct members and those of groups invited into it,
	// never members inherited from parent groups. The group is a path
	// ("acme/reviewers"). ErrNotFound when it does not exist or is not
	// visible.
	ReviewerGroupMembers(ctx context.Context, group string) ([]User, error)
}

// WeightWriter sets an issue's weight field, on forges that license one
// (Caps.Weight): GitLab Premium. A nil weight clears it. Forges without the
// field carry weights on labels, which IssueWriter.SetLabels already writes.
type WeightWriter interface {
	SetWeight(ctx context.Context, ref Ref, weight *int) error
}

// AssigneeWriter replaces an issue's assignees. GitLab sends the user ids and
// GitHub the logins; callers pass whole users. An empty list unassigns.
type AssigneeWriter interface {
	SetAssignees(ctx context.Context, ref Ref, assignees []User) error
}

// MilestoneWriter sets an issue's milestone, the sprint on forges whose
// sprints are milestones (GitLab Free, GitHub). milestoneID 0 clears it.
// The id is the one Milestone.ID reports; a forge whose ids are per
// repository resolves it by title for the issue's project.
type MilestoneWriter interface {
	SetMilestone(ctx context.Context, ref Ref, milestoneID int64) error
}
