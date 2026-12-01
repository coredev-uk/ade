package startwork_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/coredev-uk/ade/internal/audit"
	"github.com/coredev-uk/ade/internal/commitprefix"
	"github.com/coredev-uk/ade/internal/forge"
	"github.com/coredev-uk/ade/internal/forge/gitlab/fake"
	"github.com/coredev-uk/ade/internal/git"
	"github.com/coredev-uk/ade/internal/startwork"
	"github.com/coredev-uk/ade/internal/startwork/swtest"
)

var tiers = []fake.Tier{fake.Free, fake.Premium}

func draftApi() startwork.Choices {
	return startwork.Choices{Repos: []string{"api"}, Mode: startwork.ModeDraft, Child: startwork.ChildAuto}
}

func TestStartDraftCreatesLinkedChildMRAndWorktree(t *testing.T) {
	for _, tier := range tiers {
		t.Run(tier.String(), func(t *testing.T) {
			h := newHarness(t, tier)
			ctx := context.Background()
			_, res, err := h.start(3, draftApi())
			if err != nil {
				t.Fatalf("start: %v\n%+v", err, res.Steps)
			}
			api := target(t, res, "api")
			if api.Child == nil || api.MR == nil || api.Worktree == "" {
				t.Fatalf("target = %+v", api)
			}

			// The child names its parent and is assigned; it copies nothing else
			// (no labels, milestone, weight or iteration), on any tier.
			child, err := h.forge.Issue(ctx, *api.Child)
			if err != nil {
				t.Fatal(err)
			}
			if child.Ref.Project != apiProj || !strings.HasPrefix(child.Description, "Parent: "+tracker+"#3") {
				t.Errorf("child = %+v", child)
			}
			if len(child.Assignees) != 1 || child.Assignees[0].Username != "sandbox-dev" {
				t.Errorf("child assignees = %v", child.Assignees)
			}
			if len(child.Labels) != 0 || child.Milestone != nil || child.Weight != nil || child.Iteration != nil {
				t.Errorf("child copied from the tracker: labels %v, milestone %+v, weight %v, iteration %+v",
					child.Labels, child.Milestone, child.Weight, child.Iteration)
			}

			// A task under the tracker in the hierarchy; the parent replaces the link.
			if typ, _ := h.srv.IssueType(*api.Child); typ != "task" {
				t.Errorf("child type = %q, want task", typ)
			}
			if got, ok := h.srv.Parent(*api.Child); !ok || got != issueRef(tracker, 3) {
				t.Errorf("hierarchy parent of %v = %v, %v; want %s#3", api.Child, got, ok, tracker)
			}
			if links, _ := h.forge.Links(ctx, issueRef(tracker, 3)); len(links) != 0 {
				t.Errorf("tracker links = %+v, want none: GitLab refuses a linked parent", links)
			}

			// Workflow label moved on the tracker.
			labels, _ := h.srv.IssueLabels(issueRef(tracker, 3))
			if !slices.Contains(labels, "workflow::in progress") {
				t.Errorf("tracker labels = %v, want workflow::in progress", labels)
			}

			// Branch per convention; draft MR from the template with Closes + parent.
			wantBranch := "3-retry-failed-webhook-deliveries"
			if api.Branch != wantBranch || !slices.Contains(h.srv.BranchNames(apiProj), wantBranch) {
				t.Errorf("branch = %q (forge has %v)", api.Branch, h.srv.BranchNames(apiProj))
			}
			mr, err := h.forge.MR(ctx, *api.MR)
			if err != nil {
				t.Fatal(err)
			}
			if !mr.Draft || mr.SourceBranch != wantBranch || mr.TargetBranch != "main" {
				t.Errorf("mr = %+v", mr)
			}
			if len(mr.Assignees) != 1 || mr.Assignees[0].Username != "sandbox-dev" {
				t.Errorf("MR assignees = %+v, want you (sandbox-dev)", mr.Assignees)
			}
			for _, want := range []string{"Closes #3", "Part of " + tracker + "#3", "## Testing"} {
				if !strings.Contains(mr.Description, want) {
					t.Errorf("MR description missing %q:\n%s", want, mr.Description)
				}
			}
			mrLabels, _ := h.srv.MRLabels(*api.MR)
			if !slices.Contains(mrLabels, "type::story") {
				t.Errorf("template quick action /label did not run: %v", mrLabels)
			}
			closing, _ := h.forge.MRsForIssue(ctx, *api.Child)
			if !slices.ContainsFunc(closing, func(m forge.MR) bool { return m.Ref == *api.MR }) {
				t.Errorf("MR does not close the child: %+v", closing)
			}

			// Worktree on the branch, tracking origin, hook ran.
			if want := filepath.Join(h.app.Root, "demo-gl", "api", wantBranch); api.Worktree != want {
				t.Errorf("worktree = %s, want %s", api.Worktree, want)
			}
			if up, err := (git.Client{}).Upstream(ctx, api.Worktree); err != nil || up != "origin/"+wantBranch {
				t.Errorf("upstream = %q, %v", up, err)
			}
			if _, err := os.Stat(filepath.Join(api.Worktree, ".hook-ran")); err != nil {
				t.Errorf("post_worktree hook did not run: %v", err)
			}
			if got := commitprefix.Read(ctx, api.Worktree); got != "GL-3" {
				t.Errorf("worktree ade.commitPrefix = %q, want GL-3", got)
			}
			if out, err := (git.Client{}).Run(ctx, api.Worktree, "config", "--get", commitprefix.KeyParent); err != nil || strings.TrimSpace(out) != "3" {
				t.Errorf("worktree ade.parent = %q, %v", out, err)
			}

			// Every forge write is audited.
			actions := h.auditActions()
			for _, want := range []string{"forge.issue.create", "forge.issue.labels", "forge.issue.parent", "forge.branch.create", "forge.mr.create", "git.worktree.add"} {
				if !slices.Contains(actions, want) {
					t.Errorf("audit log lacks %s: %v", want, actions)
				}
			}
			if slices.Contains(actions, "forge.issue.link") {
				t.Errorf("a task placed under its tracker was also linked: %v", actions)
			}
			if slices.Contains(actions, "forge.issue.iteration") {
				t.Errorf("start work wrote an iteration: %v", actions)
			}
			var started bool
			for _, ev := range h.drain() {
				started = started || ev.Kind == "work.started"
			}
			if !started {
				t.Error("no work.started event")
			}
		})
	}
}

func TestStartIsIdempotent(t *testing.T) {
	for _, tier := range tiers {
		t.Run(tier.String(), func(t *testing.T) {
			h := newHarness(t, tier)
			_, first, err := h.start(3, draftApi())
			if err != nil {
				t.Fatal(err)
			}
			h.drain()
			before := h.writes()
			plan, second, err := h.start(3, draftApi())
			if err != nil {
				t.Fatal(err)
			}
			if got := h.writes() - before; got != 0 {
				t.Errorf("re-run made %d forge writes, want 0", got)
			}
			if plan.Pending() != 0 || second.Created() != 0 {
				t.Errorf("re-run pending=%d created=%d: %+v", plan.Pending(), second.Created(), second.Steps)
			}
			a, b := target(t, first, "api"), target(t, second, "api")
			if *a.Child != *b.Child || *a.MR != *b.MR || a.Branch != b.Branch || a.Worktree != b.Worktree {
				t.Errorf("IDs changed between runs:\n first  %+v\n second %+v", a, b)
			}
			var resumed bool
			for _, ev := range h.drain() {
				resumed = resumed || ev.Kind == "work.resumed"
			}
			if !resumed {
				t.Error("no work.resumed event for the no-op run")
			}
		})
	}
}

func TestStartResumesAfterFailure(t *testing.T) {
	for _, tc := range []struct{ point, childType string }{{"CreateBranch", ""}, {"LinkIssues", "issue"}, {"CreateMR", ""}} {
		childType := tc.childType
		t.Run(tc.point, func(t *testing.T) {
			h := newHarness(t, fake.Free)
			h.m.Conventions.ChildType = childType
			point := tc.point
			h.forge.FailNext(point, errBoom)
			_, res, err := h.start(3, draftApi())
			if err == nil || !strings.Contains(err.Error(), "boom") {
				t.Fatalf("err = %v, want the injected failure", err)
			}
			api := target(t, res, "api")
			if api.Child == nil {
				t.Fatal("child was not created before the failure")
			}
			if countOutcome(res, "failed") != 1 {
				t.Errorf("steps = %+v", res.Steps)
			}
			child := *api.Child

			_, res2, err := h.start(3, draftApi())
			if err != nil {
				t.Fatalf("resume: %v\n%+v", err, res2.Steps)
			}
			api2 := target(t, res2, "api")
			if *api2.Child != child {
				t.Errorf("resume created another child: %v then %v", child, api2.Child)
			}
			if api2.MR == nil || api2.Worktree == "" || api2.Branch == "" {
				t.Errorf("resume left work missing: %+v", api2)
			}
			issues, _ := h.forge.ListIssues(context.Background(), forge.IssueQuery{Project: apiProj, State: "all"})
			n := 0
			for _, is := range issues {
				if strings.HasPrefix(is.Description, "Parent: "+tracker+"#3") {
					n++
				}
			}
			if n != 1 {
				t.Errorf("%d children carry the Parent: line, want 1", n)
			}
			links, _ := h.forge.Links(context.Background(), issueRef(tracker, 3))
			linked := slices.ContainsFunc(links, func(l forge.Link) bool { return l.Ref == child })
			if parent, placed := h.srv.Parent(child); childType == "issue" && !linked || childType == "" && (!placed || parent != issueRef(tracker, 3)) {
				t.Errorf("child not tied to the tracker after resume: links %+v, parent %v %v", links, parent, placed)
			}
		})
	}
}

func TestBranchOnlyThenMR(t *testing.T) {
	h := newHarness(t, fake.Free)
	ch := draftApi()
	ch.Mode = startwork.ModeBranch
	_, res, err := h.start(4, ch)
	if err != nil {
		t.Fatal(err)
	}
	api := target(t, res, "api")
	if api.Child == nil || api.Branch == "" || api.Worktree == "" || api.MR != nil {
		t.Fatalf("branch only target = %+v", api)
	}
	for _, a := range h.auditActions() {
		if a == "forge.mr.create" {
			t.Fatal("Branch only created an MR")
		}
	}
	mrs, _ := h.forge.ListMRs(context.Background(), forge.MRQuery{Project: apiProj, SourceBranch: api.Branch, State: "all"})
	if len(mrs) != 0 {
		t.Fatalf("MRs on the branch: %+v", mrs)
	}

	// `M` later: only the MR, from the same template.
	before := h.writes()
	ch.OnlyMR, ch.Mode = true, startwork.ModeDraft
	_, res, err = h.start(4, ch)
	if err != nil {
		t.Fatal(err)
	}
	api2 := target(t, res, "api")
	if api2.MR == nil || *api2.Child != *api.Child || api2.Branch != api.Branch {
		t.Fatalf("after M: %+v", api2)
	}
	if got := h.writes() - before; got != 1 {
		t.Errorf("M made %d writes, want exactly the MR", got)
	}
	mr, _ := h.forge.MR(context.Background(), *api2.MR)
	if !mr.Draft || !strings.Contains(mr.Description, "## Testing") || !strings.Contains(mr.Description, "Closes #") {
		t.Errorf("mr from template = %+v", mr)
	}
	// And M again finds the MR.
	before = h.writes()
	_, res, err = h.start(4, ch)
	if err != nil || res.Created() != 0 || h.writes() != before {
		t.Errorf("second M created %d (err %v, %d writes)", res.Created(), err, h.writes()-before)
	}
}

func TestOnlyMRNeedsABranch(t *testing.T) {
	h := newHarness(t, fake.Free)
	ch := draftApi()
	ch.OnlyMR = true
	before := h.writes()
	_, _, err := h.start(4, ch)
	if err == nil || !strings.Contains(err.Error(), "ade start") {
		t.Fatalf("err = %v, want a hint to run start first", err)
	}
	if h.writes() != before {
		t.Error("a failed M still wrote to the forge")
	}
}

func TestBrowseWritesNothing(t *testing.T) {
	h := newHarness(t, fake.Free)
	res := h.resolve(3)
	reqs := len(h.srv.Requests())
	ch := draftApi()
	ch.Mode = startwork.ModeBrowse
	_, out, err := h.env.Start(context.Background(), res, ch, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(h.srv.Requests()) - reqs; got != 0 {
		t.Errorf("browse made %d forge requests, want none", got)
	}
	for _, a := range h.auditActions() {
		if strings.HasPrefix(a, "forge.") {
			t.Errorf("browse audited a forge action: %s", a)
		}
	}
	api := target(t, out, "api")
	if want := filepath.Join(h.app.Root, "demo-gl", "api", "main"); api.Worktree != want || api.Child != nil || api.MR != nil {
		t.Errorf("browse target = %+v, want the baseline tree %s", api, want)
	}
	if labels, _ := h.srv.IssueLabels(issueRef(tracker, 3)); slices.Contains(labels, "workflow::in progress") {
		t.Error("browse moved the workflow label")
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	h := newHarness(t, fake.Free)
	r := h.resolve(3)
	before := h.writes()
	plan, res, err := h.env.Start(context.Background(), r, draftApi(), true)
	if err != nil {
		t.Fatal(err)
	}
	if h.writes() != before || !res.DryRun || plan.Writes() < 5 {
		t.Errorf("dry run: writes %d→%d, dry=%v, planned writes=%d", before, h.writes(), res.DryRun, plan.Writes())
	}
	if _, err := os.Stat(filepath.Join(h.app.Root, "demo-gl", "api", "3-retry-failed-webhook-deliveries")); err == nil {
		t.Error("dry run created a worktree")
	}
	if actions := h.auditActions(); !slices.Equal(actions, []string{"start.plan"}) {
		t.Errorf("audit = %v, want one start.plan entry", actions)
	}
}

func TestDryRunAccountsForTheWorkflowLabel(t *testing.T) {
	for _, tc := range []struct {
		name     string
		sync     string
		choose   func(*startwork.Choices)
		wantStep bool
		wantNote string
	}{
		{"auto", "auto", nil, true, ""},
		{"unset is ask", "", nil, false, "would set workflow::in progress on " + tracker + "#3 (sync = ask: pass --move-label to apply)"},
		{"ask with --move-label", "ask", func(c *startwork.Choices) { c.MoveLabel = true }, true, ""},
		{"auto with --no-move-label", "auto", func(c *startwork.Choices) { c.NoMoveLabel = true }, false, "--no-move-label: not applied"},
		{"off", "off", nil, false, "not moved (sync = off)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, fake.Free)
			h.m.Labels.Workflow.Sync = tc.sync
			r := h.resolve(3)
			ch := draftApi()
			if tc.choose != nil {
				tc.choose(&ch)
			}
			before := h.writes()
			_, res, err := h.env.Start(context.Background(), r, ch, true)
			if err != nil {
				t.Fatal(err)
			}
			if h.writes() != before {
				t.Error("dry run wrote")
			}
			var step *startwork.StepResult
			for i, s := range res.Steps {
				if s.Kind == startwork.StepWorkflow {
					step = &res.Steps[i]
				}
			}
			if (step != nil) != tc.wantStep {
				t.Fatalf("workflow step = %+v, want present=%v", step, tc.wantStep)
			}
			if step != nil && (!step.Write || step.Outcome != startwork.OutcomeWould) {
				t.Errorf("workflow step = %+v, want a write that would run", step)
			}
			var note string
			for _, n := range res.Notes {
				if strings.HasPrefix(n, "workflow label:") {
					note = n
				}
			}
			if tc.wantNote == "" && note != "" || !strings.Contains(note, tc.wantNote) {
				t.Errorf("notes = %q, want a workflow label note containing %q", res.Notes, tc.wantNote)
			}
		})
	}
}

func TestRealRunWithAskLeavesTheLabelAndSaysSo(t *testing.T) {
	h := newHarness(t, fake.Free)
	h.m.Labels.Workflow.Sync = ""
	_, res, err := h.start(3, draftApi())
	if err != nil {
		t.Fatal(err)
	}
	if labels, _ := h.srv.IssueLabels(issueRef(tracker, 3)); slices.Contains(labels, "workflow::in progress") {
		t.Errorf("unset sync moved the label without --move-label: %v", labels)
	}
	if !slices.ContainsFunc(res.Notes, func(n string) bool { return strings.Contains(n, "pass --move-label to apply") }) {
		t.Errorf("notes = %q, want one saying how to move the label", res.Notes)
	}
}

func TestStrippingQuickActionsOnlyAffectsThisMR(t *testing.T) {
	h := newHarness(t, fake.Free)
	ch := draftApi()
	ch.StripActions = []string{"assign_reviewer"}
	plan, res, err := h.start(3, ch)
	if err != nil {
		t.Fatal(err)
	}
	api := target(t, res, "api")
	if rev, _ := h.srv.MRReviewers(*api.MR); len(rev) != 0 {
		t.Errorf("stripped template still requested review from %v", rev)
	}
	if labels, _ := h.srv.MRLabels(*api.MR); !slices.Contains(labels, "type::story") {
		t.Errorf("unstripped /label was lost: %v", labels)
	}
	// The plan listed what the template would do.
	var summaries []string
	for _, qa := range plan.Targets[0].MR.Actions {
		summaries = append(summaries, qa.Summary)
	}
	if !slices.Contains(summaries, "request review from @reviewer-rae") {
		t.Errorf("template actions = %v", summaries)
	}

	// Kept, the same template requests the review.
	h2 := newHarness(t, fake.Free)
	_, res, err = h2.start(3, draftApi())
	if err != nil {
		t.Fatal(err)
	}
	if rev, _ := h2.srv.MRReviewers(*target(t, res, "api").MR); !slices.Equal(rev, []string{"reviewer-rae"}) {
		t.Errorf("kept template reviewers = %v, want reviewer-rae", rev)
	}
	// The template in the repo is untouched.
	body, _ := h.forge.ReadFile(context.Background(), apiProj, "main", startwork.TemplateDir+"/Default.md")
	if string(body) != defaultTemplate {
		t.Errorf("repo template changed: %q", body)
	}
}

func TestEditedMRBodyReplacesTemplate(t *testing.T) {
	h := newHarness(t, fake.Free)
	ch := draftApi()
	ch.MRBody = "Closes " + startwork.ChildPlaceholder + "\n\nhand written\n"
	_, res, err := h.start(3, ch)
	if err != nil {
		t.Fatal(err)
	}
	api := target(t, res, "api")
	mr, _ := h.forge.MR(context.Background(), *api.MR)
	if want := "Closes #" + strconv.Itoa(api.Child.IID) + "\n\nhand written"; strings.TrimSpace(mr.Description) != want {
		t.Errorf("description = %q, want %q", mr.Description, want)
	}
	if labels, _ := h.srv.MRLabels(*api.MR); len(labels) != 0 {
		t.Errorf("template ran though the body was replaced: %v", labels)
	}
}

func TestExistingChildIsFoundByLinkAndBranch(t *testing.T) {
	// tracker#2: web!1 (draft) and its child web#1 are seeded.
	h := newHarness(t, fake.Free)
	h.remote["web"].Branch("1-paginate-the-audit-log-view")
	ch := startwork.Choices{Repos: []string{"web"}, Mode: startwork.ModeDraft, Child: startwork.ChildAuto}
	before := h.writes()
	plan, res, err := h.start(2, ch)
	if err != nil {
		t.Fatal(err)
	}
	web := target(t, res, "web")
	if web.Child == nil || web.Child.String() != webProj+"#1" || web.MR == nil || web.MR.String() != webProj+"!1" {
		t.Fatalf("web target = %+v", web)
	}
	if h.writes() != before {
		t.Errorf("starting seeded work wrote to the forge (%d writes)", h.writes()-before)
	}
	// Only the missing local checkout was left to do.
	for _, s := range plan.Steps {
		if !s.Done && s.Kind != startwork.StepWorktree && s.Kind != startwork.StepWorkspace {
			t.Errorf("unexpected pending step %+v", s)
		}
	}
	if web.Worktree == "" {
		t.Error("worktree for the existing branch was not added")
	}
}

func TestWorkflowLabelMoves(t *testing.T) {
	cases := []struct {
		name   string
		labels []string // set on tracker#3 before starting
		sync   string
		choice func(*startwork.Choices)
		want   []string // workflow labels after
	}{
		{"none → in progress", nil, "auto", nil, []string{"workflow::in progress"}},
		{"removes the old label explicitly", []string{"workflow::backlog"}, "auto", nil, []string{"workflow::in progress"}},
		{"removes every other workflow label (Free keeps them all)", []string{"workflow::backlog", "workflow::blocked"}, "auto", nil, []string{"workflow::in progress"}},
		{"already there is untouched", []string{"workflow::in progress"}, "auto", nil, []string{"workflow::in progress"}},
		{"further along is never moved back", []string{"workflow::in review"}, "auto", nil, []string{"workflow::in review"}},
		{"done stays done", []string{"workflow::done"}, "auto", nil, []string{"workflow::done"}},
		{"off does nothing", []string{"workflow::backlog"}, "off", nil, []string{"workflow::backlog"}},
		{"unset is ask: nothing without confirmation", []string{"workflow::backlog"}, "", nil, []string{"workflow::backlog"}},
		{"unset with confirmation moves", []string{"workflow::backlog"}, "", func(c *startwork.Choices) { c.MoveLabel = true }, []string{"workflow::in progress"}},
		{"ask without confirmation does nothing", []string{"workflow::backlog"}, "ask", nil, []string{"workflow::backlog"}},
		{"ask with confirmation moves", []string{"workflow::backlog"}, "ask", func(c *startwork.Choices) { c.MoveLabel = true }, []string{"workflow::in progress"}},
		{"auto declined with --no-move-label or in the dialog", []string{"workflow::backlog"}, "auto", func(c *startwork.Choices) { c.NoMoveLabel = true }, []string{"workflow::backlog"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, fake.Free)
			h.m.Labels.Workflow.Sync = tc.sync
			if len(tc.labels) > 0 {
				if err := h.forge.SetLabels(context.Background(), issueRef(tracker, 3), tc.labels, nil); err != nil {
					t.Fatal(err)
				}
			}
			ch := draftApi()
			if tc.choice != nil {
				tc.choice(&ch)
			}
			if _, _, err := h.start(3, ch); err != nil {
				t.Fatal(err)
			}
			labels, _ := h.srv.IssueLabels(issueRef(tracker, 3))
			var got []string
			for _, l := range labels {
				if strings.HasPrefix(l, "workflow::") {
					got = append(got, l)
				}
			}
			slices.Sort(got)
			if !slices.Equal(got, tc.want) {
				t.Errorf("workflow labels = %v, want %v", got, tc.want)
			}
			if !slices.Contains(labels, "type::story") || !slices.Contains(labels, "app::api") {
				t.Errorf("unrelated labels lost: %v", labels)
			}
		})
	}
}

func TestCrossRepoItemGetsAChildInEach(t *testing.T) {
	h := newHarness(t, fake.Free)
	r := h.resolve(8) // app::api + app::web
	ch := startwork.DefaultChoices(h.m, r.Item)
	if !slices.Equal(ch.Repos, []string{"api", "web"}) {
		t.Fatalf("preselected repos = %v, want both", ch.Repos)
	}
	_, res, err := h.env.Start(context.Background(), r, ch, false)
	if err != nil {
		t.Fatal(err)
	}
	api, web := target(t, res, "api"), target(t, res, "web")
	if api.Child == nil || web.Child == nil || api.Child.Project != apiProj || web.Child.Project != webProj {
		t.Fatalf("children = %+v / %+v", api, web)
	}
	if api.MR == nil || web.MR == nil {
		t.Errorf("MRs = %v / %v", api.MR, web.MR)
	}
	// One label move for the item, not one per repo.
	n := 0
	for _, a := range h.auditActions() {
		if a == "forge.issue.labels" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d label moves, want 1", n)
	}
	for _, child := range []*forge.Ref{api.Child, web.Child} {
		if got, ok := h.srv.Parent(*child); !ok || got != issueRef(tracker, 8) {
			t.Errorf("hierarchy parent of %v = %v, %v; want %s#8", child, got, ok, tracker)
		}
	}
}

func TestNoChildPrefixUsesBranchNumber(t *testing.T) {
	h := newHarness(t, fake.Free)
	h.m.Conventions.CommitPrefix = "GL-{parent}/{child}"
	h.m.Conventions.Branch = "57-{slug}" // a leading number that is not the tracker iid
	ch := draftApi()
	ch.Child = startwork.ChildNever
	_, res, err := h.start(4, ch)
	if err != nil {
		t.Fatal(err)
	}
	api := target(t, res, "api")
	if api.Child != nil || !strings.HasPrefix(api.Branch, "57-") {
		t.Fatalf("target = %+v", api)
	}
	if got := commitprefix.Read(context.Background(), api.Worktree); got != "GL-4/57" {
		t.Errorf("worktree ade.commitPrefix = %q, want GL-4/57", got)
	}
}

func TestStartInstallsTheCommitHookOnlyWhenTheManifestOptsIn(t *testing.T) {
	for _, optIn := range []bool{false, true} {
		h := newHarness(t, fake.Free)
		h.m.Conventions.CommitPrefix = "GL-{parent}"
		h.m.Conventions.CommitPrefixHook = optIn
		_, res, err := h.start(3, draftApi())
		if err != nil {
			t.Fatal(err)
		}
		api := target(t, res, "api")
		out, cfgErr := (git.Client{}).Run(context.Background(), api.Worktree, "config", "--worktree", "--get", "core.hooksPath")
		hooks := filepath.Join(strings.TrimSpace(out), "commit-msg")
		if !optIn {
			if cfgErr == nil || slices.Contains(h.auditActions(), "git.hook.install") {
				t.Errorf("hook installed although the manifest did not ask: %q %v", out, h.auditActions())
			}
			continue
		}
		if cfgErr != nil {
			t.Fatalf("core.hooksPath not set in %s: %v", api.Worktree, cfgErr)
		}
		if fi, err := os.Stat(hooks); err != nil || fi.Mode()&0o111 == 0 {
			t.Errorf("commit-msg hook at %s: %v", hooks, err)
		}
		if !slices.Contains(h.auditActions(), "git.hook.install") {
			t.Errorf("install not audited: %v", h.auditActions())
		}
		if _, _, err := h.start(3, draftApi()); err != nil {
			t.Fatal(err)
		}
		if n := strings.Count(strings.Join(h.auditActions(), " "), "git.hook.install"); n != 1 {
			t.Errorf("git.hook.install audited %d times across two starts: %v", n, h.auditActions())
		}
	}
}

// draftRecorder keeps the MR drafts start work hands to the forge.
type draftRecorder struct {
	*swtest.Mirror
	drafts []forge.MRDraft
}

func (r *draftRecorder) CreateMR(ctx context.Context, d forge.MRDraft) (forge.MR, error) {
	r.drafts = append(r.drafts, d)
	return r.Mirror.CreateMR(ctx, d)
}

// The prefix handed to the forge for MR creation follows the
// same {child} rule as the worktree's: no child issue, so the branch's number.
func TestNoChildMRDraftCarriesTheBranchNumberPrefix(t *testing.T) {
	h := newHarness(t, fake.Free)
	rec := &draftRecorder{Mirror: h.forge}
	h.env.Forge = rec
	h.m.Conventions.CommitPrefix = "GL-{parent}/{child}"
	h.m.Conventions.Branch = "57-{slug}"
	ch := draftApi()
	ch.Child = startwork.ChildNever
	if _, _, err := h.start(4, ch); err != nil {
		t.Fatal(err)
	}
	if len(rec.drafts) != 1 || rec.drafts[0].CommitPrefix != "GL-4/57" {
		t.Errorf("MR drafts = %+v, want one with CommitPrefix GL-4/57", rec.drafts)
	}
}

func TestNoChildMeansBranchAndMRReferenceTracker(t *testing.T) {
	h := newHarness(t, fake.Free)
	ch := draftApi()
	ch.Child = startwork.ChildNever
	_, res, err := h.start(4, ch)
	if err != nil {
		t.Fatal(err)
	}
	api := target(t, res, "api")
	if api.Child != nil || api.Branch != "4-remove-the-legacy-csv-export-path" || api.MR == nil {
		t.Fatalf("target = %+v", api)
	}
	mr, _ := h.forge.MR(context.Background(), *api.MR)
	if !strings.Contains(mr.Description, "Closes "+tracker+"#4") {
		t.Errorf("MR does not close the tracker issue:\n%s", mr.Description)
	}
	if strings.Contains(mr.Description, "Part of") {
		t.Errorf("redundant parent mention:\n%s", mr.Description)
	}
	for _, a := range h.auditActions() {
		if a == "forge.issue.create" || a == "forge.issue.link" {
			t.Errorf("child policy never still wrote %s", a)
		}
	}
	// Re-run: found by exact branch name, so nothing is created.
	before := h.writes()
	if _, res2, err := h.start(4, ch); err != nil || res2.Created() != 0 || h.writes() != before {
		t.Errorf("re-run without child: created %d, %v", res2.Created(), err)
	}
}

func TestTrackerProjectAsTargetNeedsNoChild(t *testing.T) {
	h := newHarness(t, fake.Free)
	h.srv.AddFile(tracker, startwork.TemplateDir+"/Default.md", "tracker template\n")
	plan, err := startwork.BuildPlan(startwork.PlanInput{
		Item: h.resolve(4).Item, Manifest: h.m, Root: h.app.Root,
		Choices: startwork.Choices{Repos: []string{startwork.TrackerRepo}, Mode: startwork.ModeBranch, Child: startwork.ChildAuto},
	})
	if err != nil {
		t.Fatal(err)
	}
	tp := plan.Targets[0]
	if tp.UseChild || !tp.Target.Tracker {
		t.Errorf("target = %+v", tp)
	}
	for _, s := range plan.Steps {
		if s.Kind == startwork.StepChild || s.Kind == startwork.StepLink {
			t.Errorf("tracker target planned %s", s.Kind)
		}
	}
	if tp.Branch != "4-remove-the-legacy-csv-export-path" {
		t.Errorf("branch = %s", tp.Branch)
	}
}

func TestUnknownRepoAndEmptySelection(t *testing.T) {
	h := newHarness(t, fake.Free)
	ch := draftApi()
	ch.Repos = []string{"nope"}
	if _, _, err := h.start(3, ch); err == nil || !strings.Contains(err.Error(), "unknown repo") {
		t.Errorf("err = %v", err)
	}
	ch.Repos = nil
	if _, _, err := h.start(3, ch); err == nil || !strings.Contains(err.Error(), "no repo chosen") {
		t.Errorf("err = %v", err)
	}
	if got := startwork.RequiredRepos(h.m, []string{"web"}); !slices.Equal(got, []string{"api"}) {
		t.Errorf("RequiredRepos(web) = %v, want api", got)
	}
	if got := startwork.RequiredRepos(h.m, []string{"web", "api"}); len(got) != 0 {
		t.Errorf("RequiredRepos(web, api) = %v, want none", got)
	}
}

func TestMissingCloneFailsTheWorktreeStepOnly(t *testing.T) {
	h := newHarness(t, fake.Free)
	if err := os.RemoveAll(filepath.Join(h.app.Root, "demo-gl", "api")); err != nil {
		t.Fatal(err)
	}
	_, res, err := h.start(3, draftApi())
	if err == nil || !strings.Contains(err.Error(), "ade project add") {
		t.Fatalf("err = %v, want a hint to add the project", err)
	}
	api := target(t, res, "api")
	if api.MR == nil {
		t.Errorf("forge work should be complete before the local step fails: %+v", api)
	}
}

func TestWorkspaceHookRunsAfterWorktree(t *testing.T) {
	h := newHarness(t, fake.Free)
	var got []startwork.WorkspaceRequest
	h.env.Workspace = func(_ context.Context, req startwork.WorkspaceRequest) error {
		if _, err := os.Stat(req.Worktree); err != nil {
			t.Errorf("workspace opened before the worktree exists: %v", err)
		}
		got = append(got, req)
		return nil
	}
	_, res, err := h.start(3, draftApi())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Repo != "api" || got[0].Project != "demo-gl" || got[0].Worktree != target(t, res, "api").Worktree ||
		got[0].Title != "3-retry-failed-webhook-deliveries" || got[0].ItemTrees["api"] != got[0].Worktree {
		t.Errorf("workspace requests = %+v", got)
	}
	// The cache has not seen the new child issue and MR yet: the request adds
	// them, so the overview and the agent skill know the work they are about.
	it := got[0].Item
	api := target(t, res, "api")
	if it.Ref.IID != 3 || got[0].Forge != "sandbox-gitlab" || got[0].Layout != "" {
		t.Errorf("request item/forge/layout = %v %q %q", it.Ref, got[0].Forge, got[0].Layout)
	}
	if len(it.Children) != 1 || it.Children[0].Ref != *api.Child || len(it.MRs) != 1 || it.MRs[0].Ref != *api.MR || it.MRs[0].SourceBranch != "3-retry-failed-webhook-deliveries" {
		t.Errorf("item after start: children %+v mrs %+v", it.Children, it.MRs)
	}

	// A host that cannot open the tab does not fail the start.
	h2 := newHarness(t, fake.Free)
	h2.env.Workspace = func(context.Context, startwork.WorkspaceRequest) error { return errBoom }
	_, res, err = h2.start(3, draftApi())
	if err != nil {
		t.Fatalf("workspace failure failed the start: %v", err)
	}
	if !slices.ContainsFunc(res.Notes, func(n string) bool { return strings.Contains(n, "workspace not opened") }) {
		t.Errorf("notes = %v", res.Notes)
	}
}

func TestResolveRefusesClosedAndUnknownIssues(t *testing.T) {
	h := newHarness(t, fake.Free)
	ctx := context.Background()
	if _, err := startwork.ResolveWith(ctx, h.forge, h.m, issueRef(tracker, 10)); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Errorf("closed issue err = %v", err)
	}
	if _, err := startwork.ResolveWith(ctx, h.forge, h.m, issueRef(tracker, 999)); err == nil {
		t.Error("unknown issue was accepted")
	}
}

func TestStartPlacesTheChildUnderTheTrackerInTheHierarchy(t *testing.T) {
	h := newHarness(t, fake.Free)
	_, res, err := h.start(3, draftApi())
	if err != nil {
		t.Fatal(err)
	}
	api := target(t, res, "api")
	if got, ok := h.srv.Parent(*api.Child); !ok || got != issueRef(tracker, 3) {
		t.Errorf("hierarchy parent of %v = %v, %v; want %s#3", api.Child, got, ok, tracker)
	}
	if !slices.Contains(h.auditActions(), "forge.issue.parent") {
		t.Errorf("the parent write is not audited: %v", h.auditActions())
	}
	for _, n := range res.Notes {
		if strings.Contains(n, "hierarchy") {
			t.Errorf("unexpected note %q", n)
		}
	}
}

// conventions.child_type = "issue" keeps the older shape: an issue, linked
// relates_to, then a hierarchy parent attempt that GitLab refuses for an issue
// under an issue, tried again on the next start.
func TestStartChildTypeIssueCreatesALinkedIssue(t *testing.T) {
	h := newHarness(t, fake.Free)
	h.m.Conventions.ChildType = "issue"
	_, res, err := h.start(3, draftApi())
	if err != nil {
		t.Fatalf("%v\n%+v", err, res.Steps)
	}
	api := target(t, res, "api")
	if typ, _ := h.srv.IssueType(*api.Child); typ != "issue" {
		t.Errorf("child type = %q, want issue", typ)
	}
	links, _ := h.forge.Links(context.Background(), issueRef(tracker, 3))
	if !slices.ContainsFunc(links, func(l forge.Link) bool { return l.Ref == *api.Child && l.Type == "relates_to" }) {
		t.Errorf("relates_to link missing: %+v", links)
	}
	if _, ok := h.srv.Parent(*api.Child); ok {
		t.Error("an issue was placed under an issue")
	}
	if !slices.Contains(h.auditActions(), "forge.issue.parent") {
		t.Errorf("the parent attempt is not audited: %v", h.auditActions())
	}
	if !slices.ContainsFunc(res.Notes, func(n string) bool { return strings.Contains(n, "does not allow") }) {
		t.Errorf("no note about the refused parent: %v", res.Notes)
	}
	before := h.mutations()
	if _, _, err := h.start(4, draftApi()); err != nil {
		t.Fatal(err)
	}
	if h.mutations() != before+1 {
		t.Errorf("the second start made %d parent attempts, want 1", h.mutations()-before)
	}
}

// A task the forge refuses to place is linked relates_to instead, and the
// notes say both.
func TestStartLinksATaskTheHierarchyRefuses(t *testing.T) {
	h := newHarness(t, fake.Free, fake.WithRefusedParents())
	_, res, err := h.start(3, draftApi())
	if err != nil {
		t.Fatalf("%v\n%+v", err, res.Steps)
	}
	api := target(t, res, "api")
	if typ, _ := h.srv.IssueType(*api.Child); typ != "task" {
		t.Errorf("child type = %q, want task", typ)
	}
	links, _ := h.forge.Links(context.Background(), issueRef(tracker, 3))
	if !slices.ContainsFunc(links, func(l forge.Link) bool { return l.Ref == *api.Child && l.Type == "relates_to" }) {
		t.Errorf("fallback relates_to link missing: %+v", links)
	}
	if !slices.ContainsFunc(res.Notes, func(n string) bool { return strings.Contains(n, "does not allow") }) {
		t.Errorf("no note about the refused parent: %v", res.Notes)
	}
	if !slices.ContainsFunc(res.Notes, func(n string) bool { return strings.Contains(n, "linked relates_to") }) {
		t.Errorf("no note that the link was written instead: %v", res.Notes)
	}
}

// GitLab nests only some pairs of types, decided per pair of work items: a
// refusal is a note for that start, the link and Parent: line stand, and the
// next start (another tracker issue, maybe another type) still tries.
func TestStartKeepsTheLinkWhenTheHierarchyRefusesAndTriesAgainNextTime(t *testing.T) {
	h := newHarness(t, fake.Free, fake.WithRefusedParents())
	_, res, err := h.start(3, draftApi())
	if err != nil {
		t.Fatalf("a refused parent must not fail the start: %v", err)
	}
	if countOutcome(res, "failed") != 0 {
		t.Errorf("steps = %+v", res.Steps)
	}
	api := target(t, res, "api")
	links, _ := h.forge.Links(context.Background(), issueRef(tracker, 3))
	if !slices.ContainsFunc(links, func(l forge.Link) bool { return l.Ref == *api.Child }) {
		t.Errorf("relates_to link missing: %+v", links)
	}
	if !slices.ContainsFunc(res.Notes, func(n string) bool { return strings.Contains(n, "hierarchy") && strings.Contains(n, "does not allow") }) {
		t.Errorf("no warning about the refused hierarchy: %v", res.Notes)
	}

	// The next tracker issue nests: it is placed, and nothing says otherwise.
	h.srv.RefuseParents(false)
	_, res2, err := h.start(4, draftApi())
	if err != nil {
		t.Fatal(err)
	}
	child := *target(t, res2, "api").Child
	if got, ok := h.srv.Parent(child); !ok || got != issueRef(tracker, 4) {
		t.Errorf("parent of %s = %v (%v), want %s", child, got, ok, issueRef(tracker, 4))
	}
	if slices.ContainsFunc(res2.Notes, func(n string) bool { return strings.Contains(n, "not placed") }) {
		t.Errorf("a placed child is reported as not placed: %v", res2.Notes)
	}
}

// A note never says "not placed" about a child that is under the tracker
// issue: an error answer is checked against the hierarchy first.
func TestStartReadsTheHierarchyBackBeforeReportingAParentError(t *testing.T) {
	h := newHarness(t, fake.Free, fake.WithParentErrorAfterPlacing("Something went wrong"))
	_, res, err := h.start(3, draftApi())
	if err != nil {
		t.Fatal(err)
	}
	child := *target(t, res, "api").Child
	if got, ok := h.srv.Parent(child); !ok || got != issueRef(tracker, 3) {
		t.Fatalf("parent of %s = %v (%v)", child, got, ok)
	}
	if slices.ContainsFunc(res.Notes, func(n string) bool { return strings.Contains(n, "not placed") }) {
		t.Errorf("a placed child is reported as not placed: %v", res.Notes)
	}
}

// An error that is not about the types (permission, a locked issue) is a note
// on each start, and each start tries once.
func TestStartNotesAParentErrorOnEveryStart(t *testing.T) {
	h := newHarness(t, fake.Free, fake.WithParentError("You do not have permission to update this work item"))
	for i, iid := range []int{3, 4} {
		_, res, err := h.start(iid, draftApi())
		if err != nil {
			t.Fatalf("start %d: a parent error must not fail the start: %v", i+1, err)
		}
		if !slices.ContainsFunc(res.Notes, func(n string) bool {
			return strings.Contains(n, "not placed under") && strings.Contains(n, "permission")
		}) {
			t.Errorf("start %d: no note about the parent: %v", i+1, res.Notes)
		}
	}
	if h.mutations() != 2 {
		t.Errorf("%d mutations, want one attempt per start", h.mutations())
	}
}

func TestStartWithoutAHierarchyIsQuiet(t *testing.T) {
	h := newHarness(t, fake.Free, fake.WithoutHierarchy())
	_, res, err := h.start(3, draftApi())
	if err != nil {
		t.Fatal(err)
	}
	if typ, _ := h.srv.IssueType(*target(t, res, "api").Child); typ != "issue" {
		t.Errorf("child type = %q, want an issue where the instance has no work items", typ)
	}
	for _, n := range res.Notes {
		if strings.Contains(n, "hierarchy") {
			t.Errorf("an instance without a hierarchy got a warning: %q", n)
		}
	}
}

// A child that is only under the tracker in the hierarchy (no link, no
// Parent: line) is found rather than created again.
func TestExistingChildIsFoundThroughTheHierarchy(t *testing.T) {
	h := newHarness(t, fake.Free)
	pair := h.srv.SeedHierarchyCases().HierarchyOnly
	ch := startwork.Choices{Repos: []string{"web"}, Mode: startwork.ModeBranch, Child: startwork.ChildAuto}
	_, res, err := h.start(pair.Tracker.IID, ch)
	if err != nil {
		t.Fatal(err)
	}
	web := target(t, res, "web")
	if web.Child == nil || *web.Child != pair.Child {
		t.Fatalf("web child = %v, want %s", web.Child, pair.Child)
	}
}

func pinned(repo, branch string) startwork.Choices {
	ch := draftApi()
	ch.Repos = []string{repo}
	ch.Branches = map[string]string{repo: branch}
	return ch
}

// mrSources lists the source branches of the MRs on branches ade made, apart
// from the ones the fake seeds.
func mrSources(t *testing.T, h *harness, project string, branches ...string) []string {
	t.Helper()
	mrs, err := h.forge.ListMRs(context.Background(), forge.MRQuery{Project: project, State: "all"})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, mr := range mrs {
		if slices.Contains(branches, mr.SourceBranch) {
			out = append(out, mr.SourceBranch)
		}
	}
	slices.Sort(out)
	return out
}

func TestPinnedNewBranchGetsItsOwnBranchMRAndWorktree(t *testing.T) {
	h := newHarness(t, fake.Free)
	if _, _, err := h.start(3, draftApi()); err != nil { // the default set of changes
		t.Fatal(err)
	}
	plan, res, err := h.start(3, pinned("api", "hotfix/retry-cache"))
	if err != nil {
		t.Fatalf("start: %v\n%+v", err, res.Steps)
	}
	api := target(t, res, "api")
	if want := filepath.Join(h.app.Root, "demo-gl", "api", "hotfix-retry-cache"); api.Worktree != want || api.Branch != "hotfix/retry-cache" {
		t.Errorf("target = %+v, want branch hotfix/retry-cache in %s", api, want)
	}
	if !plan.Targets[0].Pinned || plan.Targets[0].Found.Branch != "" {
		t.Errorf("target plan = %+v, want a pinned branch that does not exist yet", plan.Targets[0])
	}
	if got := countOutcome(res, startwork.OutcomeCreated); got != 3 { // branch, MR, worktree; the child is reused
		t.Errorf("%d steps created, want 3: %+v", got, res.Steps)
	}
	if got := mrSources(t, h, apiProj, "3-retry-failed-webhook-deliveries", "hotfix/retry-cache"); len(got) != 2 {
		t.Errorf("MR source branches = %v: want one MR per branch", got)
	}

	// Again: the pinned branch is now found, with its MR and worktree.
	before := h.writes()
	plan, _, err = h.start(3, pinned("api", "hotfix/retry-cache"))
	if err != nil {
		t.Fatal(err)
	}
	if h.writes() != before || plan.Pending() != 0 {
		t.Errorf("re-run: %d writes, %d pending steps, want none", h.writes()-before, plan.Pending())
	}
}

func TestPinnedExistingBranchIsReusedWithoutCreatingIt(t *testing.T) {
	h := newHarness(t, fake.Free)
	ctx := context.Background()
	if _, err := h.forge.CreateBranch(ctx, apiProj, "second-set", "main"); err != nil {
		t.Fatal(err)
	}
	h.forge.FailNext("CreateBranch", errBoom) // any CreateBranch from here on fails the test
	plan, res, err := h.start(3, pinned("api", "second-set"))
	if err != nil {
		t.Fatalf("start: %v\n%+v", err, res.Steps)
	}
	tp := plan.Targets[0]
	if !tp.Pinned || tp.Found.Branch != "second-set" || tp.Branch != "second-set" {
		t.Fatalf("target plan = %+v, want the existing second-set", tp)
	}
	api := target(t, res, "api")
	if api.MR == nil || api.Worktree != filepath.Join(h.app.Root, "demo-gl", "api", "second-set") {
		t.Fatalf("target = %+v: want a new MR and the worktree of second-set", api)
	}
	if got := mrSources(t, h, apiProj, "second-set"); len(got) != 1 {
		t.Errorf("MRs from second-set = %v, want one", got)
	}

	// The worktree of the branch is reused, not added again.
	plan, _, err = h.start(3, pinned("api", "second-set"))
	if err != nil {
		t.Fatal(err)
	}
	if plan.Pending() != 0 {
		t.Errorf("re-run has %d pending steps: %+v", plan.Pending(), plan.Steps)
	}
	for _, s := range plan.Steps {
		if s.Kind == startwork.StepWorktree && !s.Done {
			t.Errorf("worktree step = %+v, want the existing tree reused", s)
		}
	}
}

func TestPinnedBranchWithItsMROpensNoNewMR(t *testing.T) {
	h := newHarness(t, fake.Free)
	_, res, err := h.start(3, draftApi())
	if err != nil {
		t.Fatal(err)
	}
	def := target(t, res, "api")
	before := h.writes()
	plan, _, err := h.start(3, pinned("api", def.Branch))
	if err != nil {
		t.Fatal(err)
	}
	if h.writes() != before || plan.Pending() != 0 || plan.Targets[0].Found.MR == nil {
		t.Errorf("pinning the existing branch: %d writes, %d pending, MR %v", h.writes()-before, plan.Pending(), plan.Targets[0].Found.MR)
	}
}

func TestPinnedBranchOnlyAffectsItsRepo(t *testing.T) {
	h := newHarness(t, fake.Free)
	ch := startwork.Choices{
		Repos: []string{"api", "web"}, Mode: startwork.ModeDraft, Child: startwork.ChildAuto,
		Branches: map[string]string{"web": "second-set"},
	}
	_, res, err := h.start(8, ch)
	if err != nil {
		t.Fatal(err)
	}
	api, web := target(t, res, "api"), target(t, res, "web")
	if web.Branch != "second-set" || !strings.HasPrefix(api.Branch, fmt.Sprint(api.Child.IID, "-")) {
		t.Errorf("branches: api %q, web %q: want api derived and web pinned", api.Branch, web.Branch)
	}
	if web.Child == nil {
		t.Error("the pinned repo got no child issue: pinning changes only the branch")
	}
}

func TestDryRunNamesThePinnedBranchAsNewOrExisting(t *testing.T) {
	h := newHarness(t, fake.Free)
	if _, err := h.forge.CreateBranch(context.Background(), apiProj, "second-set", "main"); err != nil {
		t.Fatal(err)
	}
	for branch, want := range map[string]string{
		"second-set": "branch for api: second-set (existing)",
		"fresh-one":  "branch for api: fresh-one (new, from main)",
	} {
		before := h.writes()
		_, res, err := h.env.Start(context.Background(), h.resolve(3), pinned("api", branch), true)
		if err != nil {
			t.Fatal(err)
		}
		if h.writes() != before || !slices.Contains(res.Notes, want) {
			t.Errorf("%s: writes %d→%d, notes %q, want %q", branch, before, h.writes(), res.Notes, want)
		}
	}
}

// OnlyChild is `ade issue child`: the child, its link and its place in the
// hierarchy, and nothing else.
func TestOnlyChildCreatesJustTheLinkedChild(t *testing.T) {
	h := newHarness(t, fake.Free)
	ch := startwork.Choices{Repos: []string{"api"}, OnlyChild: true}
	branchesBefore := h.srv.BranchNames(apiProj)

	_, res, err := h.env.Start(context.Background(), h.resolve(3), ch, true)
	if err != nil || h.mutations() != 0 {
		t.Fatalf("dry run: %v, %d writes", err, h.mutations())
	}
	for _, s := range res.Steps {
		if s.Kind != startwork.StepChild && s.Kind != startwork.StepLink {
			t.Errorf("dry run plans a %s step: %+v", s.Kind, s)
		}
	}

	_, res, err = h.start(3, ch)
	if err != nil {
		t.Fatalf("%v\n%+v", err, res.Steps)
	}
	api := target(t, res, "api")
	if api.Child == nil || api.MR != nil || api.Worktree != "" || api.Branch != "" {
		t.Fatalf("target = %+v: want a child and nothing more", api)
	}
	if got, ok := h.srv.Parent(*api.Child); !ok || got != issueRef(tracker, 3) {
		t.Errorf("hierarchy parent = %v, %v", got, ok)
	}
	if branches := h.srv.BranchNames(apiProj); !slices.Equal(branches, branchesBefore) {
		t.Errorf("branches %v -> %v: a branch was made", branchesBefore, branches)
	}
	actions := h.auditActions()
	for _, want := range []string{"forge.issue.create", "forge.issue.parent"} {
		if !slices.Contains(actions, want) {
			t.Errorf("audit lacks %s: %v", want, actions)
		}
	}
	for _, not := range []string{"forge.branch.create", "forge.mr.create", "forge.issue.labels", "forge.issue.link"} {
		if slices.Contains(actions, not) {
			t.Errorf("audit has %s: %v", not, actions)
		}
	}

	// Run again: the child is found, nothing is written.
	before := h.mutations()
	_, res, err = h.start(3, ch)
	if err != nil || res.Created() != 0 || h.mutations() != before {
		t.Fatalf("second run: %v, created %d, writes %d→%d", err, res.Created(), before, h.mutations())
	}
}

// stepOutcome is the outcome of the first step of kind in res, "" when none.
func stepOutcome(res startwork.Result, kind startwork.StepKind) (outcome, errText string) {
	for _, s := range res.Steps {
		if s.Kind == kind {
			return s.Outcome, s.Error
		}
	}
	return "", ""
}

// withInstall gives api install hooks and the harness a data directory for
// their markers.
func withInstall(h *harness, cmds ...string) {
	h.app.Paths.DataDir = filepath.Join(h.dir, "data")
	r := h.m.Repos["api"]
	r.Hooks.Install = cmds
	h.m.Repos["api"] = r
}

// Work started elsewhere (or whose tree was removed) is picked up again: the
// re-run writes nothing to the forge, adds the worktree, runs the repo's
// install hooks in it and opens the workspace there.
func TestRerunAddsTheMissingWorktreeAndInstallsIt(t *testing.T) {
	h := newHarness(t, fake.Free)
	// The projects root is reached through a symlink (~/ade on another disk):
	// the install is remembered under the tree's real path, as workspaces and
	// `git worktree list` name it, so the next run finds it done.
	link := filepath.Join(h.dir, "root-link")
	if err := os.Symlink(h.app.Root, link); err != nil {
		t.Fatal(err)
	}
	h.app.Root = link
	_, first, err := h.start(3, draftApi())
	if err != nil {
		t.Fatal(err)
	}
	tree := target(t, first, "api").Worktree
	// Deleted outside git: git still lists it until a prune.
	if err := os.RemoveAll(tree); err != nil {
		t.Fatal(err)
	}
	withInstall(h, "echo run >> .installed")
	var opened []string
	h.env.Workspace = func(_ context.Context, req startwork.WorkspaceRequest) error {
		if _, err := os.Stat(filepath.Join(req.Worktree, ".installed")); err != nil {
			t.Errorf("workspace opened before the install ran: %v", err)
		}
		opened = append(opened, req.Worktree)
		return nil
	}

	before := h.writes()
	plan, res, err := h.start(3, draftApi())
	if err != nil {
		t.Fatal(err)
	}
	if plan.Writes() != 0 || h.writes() != before {
		t.Errorf("re-run planned %d forge writes and made %d", plan.Writes(), h.writes()-before)
	}
	if o, _ := stepOutcome(res, startwork.StepWorktree); o != startwork.OutcomeCreated {
		t.Errorf("worktree step %q, want created", o)
	}
	if o, e := stepOutcome(res, startwork.StepInstall); o != startwork.OutcomeCreated {
		t.Errorf("install step %q (%s), want created", o, e)
	}
	if got := target(t, res, "api").Worktree; got != tree || len(opened) != 1 || opened[0] != tree {
		t.Errorf("worktree %s, workspace opened on %v, want %s", got, opened, tree)
	}
	if res.Reopened() {
		t.Error("a run that added the tree counts as a plain reopen")
	}
	if !slices.Contains(h.auditActions(), "git.hook") {
		t.Errorf("install command not audited: %v", h.auditActions())
	}

	// The install is remembered: the next run only opens the workspace.
	plan, res, err = h.start(3, draftApi())
	if err != nil {
		t.Fatal(err)
	}
	if plan.Pending() != 0 || !res.Reopened() {
		t.Errorf("third run pending=%d reopened=%v: %+v", plan.Pending(), res.Reopened(), res.Steps)
	}
	if o, _ := stepOutcome(res, startwork.StepInstall); o != startwork.OutcomeExists {
		t.Errorf("install step %q on the third run, want exists", o)
	}
	if b, err := os.ReadFile(filepath.Join(tree, ".installed")); err != nil || string(b) != "run\n" {
		t.Errorf(".installed = %q, %v: want the hooks to have run once", b, err)
	}
}

// A failing install fails its step only: the tree is usable and the workspace
// still opens, and the error says where to see the output.
func TestFailedInstallStillOpensTheWorkspace(t *testing.T) {
	h := newHarness(t, fake.Free)
	withInstall(h, "exit 3")
	var opened int
	h.env.Workspace = func(context.Context, startwork.WorkspaceRequest) error { opened++; return nil }
	_, res, err := h.start(3, draftApi())
	if err == nil || !strings.Contains(err.Error(), "ade ws install") {
		t.Fatalf("err = %v, want the failed install with its hint", err)
	}
	if o, _ := stepOutcome(res, startwork.StepInstall); o != startwork.OutcomeFailed {
		t.Errorf("install step %q, want failed", o)
	}
	if o, _ := stepOutcome(res, startwork.StepWorkspace); o != startwork.OutcomeCreated || opened != 1 {
		t.Errorf("workspace step %q, opened %d times", o, opened)
	}
	// The next start tries again.
	plan, _, _ := h.start(3, draftApi())
	if i := slices.IndexFunc(plan.Steps, func(s startwork.Step) bool { return s.Kind == startwork.StepInstall }); i < 0 || plan.Steps[i].Done {
		t.Errorf("install step after a failure: %+v", plan.Steps)
	}
}

func based(repo, base string) startwork.Choices {
	ch := draftApi()
	ch.Repos = []string{repo}
	ch.Bases = map[string]string{repo: base}
	return ch
}

func worktreeConfig(t *testing.T, dir, key string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "config", "--worktree", "--get", key).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// A base carries into the branch, the MR target and ade.target, and the dry
// run shows it.
func TestBaseBranchIsCarriedIntoBranchMRAndWorktreeConfig(t *testing.T) {
	h := newHarness(t, fake.Free)
	ctx := context.Background()
	if _, err := h.forge.CreateBranch(ctx, apiProj, "release/1.2", "main"); err != nil {
		t.Fatal(err)
	}

	before := h.writes()
	_, dry, err := h.env.Start(ctx, h.resolve(3), based("api", "release/1.2"), true)
	if err != nil || h.writes() != before {
		t.Fatalf("dry run: %v, %d writes", err, h.writes()-before)
	}
	var texts []string
	for _, s := range dry.Steps {
		texts = append(texts, s.Text)
	}
	for _, want := range []string{"create branch <child iid>-retry-failed-webhook-deliveries from release/1.2", "→ release/1.2", ", ade.target release/1.2"} {
		if !slices.ContainsFunc(texts, func(s string) bool { return strings.Contains(s, want) }) {
			t.Errorf("dry run steps %q lack %q", texts, want)
		}
	}

	plan, res, err := h.start(3, based("api", "release/1.2"))
	if err != nil {
		t.Fatalf("start: %v\n%+v", err, res.Steps)
	}
	if tp := plan.Targets[0]; tp.Base != "release/1.2" || !tp.BaseChosen || tp.MR.Target != "release/1.2" {
		t.Errorf("target plan base %q chosen %v, MR target %q", tp.Base, tp.BaseChosen, tp.MR.Target)
	}
	api := target(t, res, "api")
	mrs, err := h.forge.ListMRs(ctx, forge.MRQuery{Project: apiProj, SourceBranch: api.Branch, State: "all"})
	if err != nil || len(mrs) != 1 || mrs[0].TargetBranch != "release/1.2" {
		t.Errorf("MRs from %s = %+v (%v), want one into release/1.2", api.Branch, mrs, err)
	}
	if got := worktreeConfig(t, api.Worktree, "ade.target"); got != "release/1.2" {
		t.Errorf("ade.target = %q, want release/1.2", got)
	}
	var from any
	es, err := h.app.Audit.Query(audit.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range es {
		if e.Action == "forge.branch.create" && strings.HasSuffix(e.Target, api.Branch) {
			from = e.Params["from"]
		}
	}
	if from != "release/1.2" {
		t.Errorf("forge.branch.create audited from %v, want release/1.2", from)
	}
}

func TestBaseBranchMissingOnTheForgeIsRefusedBeforeAnyWrite(t *testing.T) {
	h := newHarness(t, fake.Free)
	before := h.writes()
	for _, dry := range []bool{true, false} {
		_, _, err := h.env.Start(context.Background(), h.resolve(3), based("api", "release/9.9"), dry)
		if err == nil || !strings.Contains(err.Error(), `base branch "release/9.9" does not exist in `+apiProj) {
			t.Errorf("dry=%v: err = %v, want a missing base branch", dry, err)
		}
	}
	if h.writes() != before {
		t.Errorf("%d writes before the base was refused", h.writes()-before)
	}
}

func TestBaseBranchIsIgnoredForBrowseAndInvalidNamesAreRefused(t *testing.T) {
	h := newHarness(t, fake.Free)
	ch := based("api", "release/9.9")
	ch.Mode = startwork.ModeBrowse
	plan, _, err := h.env.Start(context.Background(), h.resolve(3), ch, true)
	if err != nil || plan.Targets[0].BaseChosen || plan.Targets[0].Base != "main" {
		t.Errorf("browse: err %v, base %q chosen %v, want the default branch", err, plan.Targets[0].Base, plan.Targets[0].BaseChosen)
	}
	if _, _, err := h.env.Start(context.Background(), h.resolve(3), based("api", "a b"), true); err == nil || !strings.Contains(err.Error(), "not a valid branch name") {
		t.Errorf("bad name: err = %v", err)
	}
}

func TestBaseBranchOtherRepoKeepsItsDefault(t *testing.T) {
	h := newHarness(t, fake.Free)
	if _, err := h.forge.CreateBranch(context.Background(), webProj, "release/2.0", "main"); err != nil {
		t.Fatal(err)
	}
	ch := startwork.Choices{
		Repos: []string{"api", "web"}, Mode: startwork.ModeDraft, Child: startwork.ChildAuto,
		Bases: map[string]string{"web": "release/2.0"},
	}
	plan, _, err := h.env.Start(context.Background(), h.resolve(8), ch, true)
	if err != nil {
		t.Fatal(err)
	}
	if api, web := plan.Targets[0], plan.Targets[1]; api.Base != "main" || api.BaseChosen || web.Base != "release/2.0" || !web.BaseChosen {
		t.Errorf("bases: api %q (%v), web %q (%v)", api.Base, api.BaseChosen, web.Base, web.BaseChosen)
	}
}

// The base is remembered: a re-run without --base, and `M` after a branch-only
// start, still cut from, target and record the release branch.
func TestBaseBranchSurvivesRerunsAndMRAfterBranchOnly(t *testing.T) {
	h := newHarness(t, fake.Free)
	ctx := context.Background()
	if _, err := h.forge.CreateBranch(ctx, apiProj, "release/1.2", "main"); err != nil {
		t.Fatal(err)
	}

	// Branch only, with a base; then the MR with no base given.
	ch := based("api", "release/1.2")
	ch.Mode = startwork.ModeBranch
	_, res, err := h.start(3, ch)
	if err != nil {
		t.Fatalf("branch only: %v\n%+v", err, res.Steps)
	}
	api := target(t, res, "api")
	bare := filepath.Join(h.app.Root, "demo-gl", "api", ".bare")
	if got := swtest.Git(t, bare, "config", "--get", "branch."+api.Branch+".adeBase"); got != "release/1.2" {
		t.Errorf("recorded base = %q, want release/1.2", got)
	}
	only := draftApi()
	only.OnlyMR = true
	plan, res, err := h.start(3, only)
	if err != nil {
		t.Fatalf("M: %v\n%+v", err, res.Steps)
	}
	if plan.Targets[0].Base != "release/1.2" || plan.Targets[0].MR.Target != "release/1.2" {
		t.Errorf("M plans base %q, MR target %q, want release/1.2", plan.Targets[0].Base, plan.Targets[0].MR.Target)
	}
	mrs, err := h.forge.ListMRs(ctx, forge.MRQuery{Project: apiProj, SourceBranch: api.Branch, State: "all"})
	if err != nil || len(mrs) != 1 || mrs[0].TargetBranch != "release/1.2" {
		t.Fatalf("MRs from %s = %+v (%v), want one into release/1.2", api.Branch, mrs, err)
	}

	// A full re-run without --base finds everything done and keeps the base.
	before := h.writes()
	plan, _, err = h.start(3, draftApi())
	if err != nil || h.writes() != before || plan.Pending() != 0 {
		t.Fatalf("re-run: %v, %d writes, %d pending", err, h.writes()-before, plan.Pending())
	}
	if tp := plan.Targets[0]; tp.Base != "release/1.2" || !tp.BaseChosen {
		t.Errorf("re-run base %q (chosen %v), want release/1.2", tp.Base, tp.BaseChosen)
	}

	// With no record (another machine), the MR's target is the base.
	swtest.Git(t, bare, "config", "--unset", "branch."+api.Branch+".adeBase")
	plan, _, err = h.env.Start(ctx, h.resolve(3), draftApi(), true)
	if err != nil {
		t.Fatal(err)
	}
	if tp := plan.Targets[0]; tp.Base != "release/1.2" || tp.Found.Base != "" {
		t.Errorf("no record: base %q (found %q), want the MR target release/1.2", tp.Base, tp.Found.Base)
	}
	// Asking for another base for work whose MR exists warns and keeps the MR's.
	plan, _, err = h.env.Start(ctx, h.resolve(3), based("api", "main"), true)
	if err != nil || plan.Targets[0].Base != "release/1.2" || len(plan.Warnings) == 0 {
		t.Errorf("--base main over an MR into release/1.2: err %v, base %q, warnings %q", err, plan.Targets[0].Base, plan.Warnings)
	}
}

// A legacy issue child (a Parent: line, no link, no hierarchy parent) keeps its
// own type: it is linked like an issue, its refused parent is remembered for
// issues only, and the next start still places a new task.
func TestExistingIssueChildIsNotTreatedAsATask(t *testing.T) {
	h := newHarness(t, fake.Free)
	ctx := context.Background()
	legacy, err := h.forge.CreateIssue(ctx, apiProj, forge.IssueDraft{Title: "Legacy child", Description: "Parent: " + tracker + "#3\n"})
	if err != nil {
		t.Fatal(err)
	}
	_, res, err := h.start(3, draftApi())
	if err != nil {
		t.Fatalf("%v\n%+v", err, res.Steps)
	}
	if api := target(t, res, "api"); api.Child == nil || *api.Child != legacy.Ref {
		t.Fatalf("child = %v, want the legacy issue %v", api.Child, legacy.Ref)
	}
	links, _ := h.forge.Links(ctx, issueRef(tracker, 3))
	if !slices.ContainsFunc(links, func(l forge.Link) bool { return l.Ref == legacy.Ref }) {
		t.Errorf("the legacy issue was not linked: %+v", links)
	}
	_, res, err = h.start(4, draftApi())
	if err != nil {
		t.Fatalf("%v\n%+v", err, res.Steps)
	}
	api := target(t, res, "api")
	if got, ok := h.srv.Parent(*api.Child); !ok || got != issueRef(tracker, 4) {
		t.Errorf("new task parent = %v, %v; an issue's refusal must not stop tasks", got, ok)
	}
	if slices.ContainsFunc(res.Notes, func(n string) bool { return strings.Contains(n, "refused earlier") }) {
		t.Errorf("a task was held back by an issue's refusal: %v", res.Notes)
	}
}

// With conventions.link leaving out relates_to a task is still placed.
func TestTaskIsPlacedWithoutARelatesToLinkConvention(t *testing.T) {
	h := newHarness(t, fake.Free)
	h.m.Conventions.Link = []string{"description"}
	_, res, err := h.start(3, draftApi())
	if err != nil {
		t.Fatalf("%v\n%+v", err, res.Steps)
	}
	api := target(t, res, "api")
	if got, ok := h.srv.Parent(*api.Child); !ok || got != issueRef(tracker, 3) {
		t.Errorf("parent = %v, %v; want the tracker", got, ok)
	}
	if slices.Contains(h.auditActions(), "forge.issue.link") {
		t.Errorf("a link was written against the manifest: %v", h.auditActions())
	}
}

// A hierarchy read that fails must not make a re-run place the task again.
func TestRerunWithAFailedHierarchyReadDoesNotPlaceTheTaskAgain(t *testing.T) {
	h := newHarness(t, fake.Free)
	if _, res, err := h.start(3, draftApi()); err != nil {
		t.Fatalf("%v\n%+v", err, res.Steps)
	}
	before := h.mutations()
	h.forge.FailNext("Children", errBoom)
	if _, _, err := h.start(3, draftApi()); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v, want the hierarchy read failure", err)
	}
	if h.mutations() != before {
		t.Errorf("%d more mutations after a failed hierarchy read", h.mutations()-before)
	}
}

// The link fallback is only noted once the link was written.
func TestRefusedTaskNoteDoesNotClaimALinkThatFailed(t *testing.T) {
	h := newHarness(t, fake.Free, fake.WithRefusedParents())
	h.forge.FailNext("LinkIssues", errBoom)
	_, res, err := h.start(3, draftApi())
	if err == nil {
		t.Fatal("the failed link did not fail the step")
	}
	if slices.ContainsFunc(res.Notes, func(n string) bool { return strings.Contains(n, "linked relates_to") }) {
		t.Errorf("a note claims a link that was not written: %v", res.Notes)
	}
}
