# Shared project manifest

A team describes how it works once, in a **manifest**, and every teammate points ADE at it. The manifest holds
conventions and structure only: no secrets, no per-person paths, nothing that differs between machines.
Each person's own settings (forge host, token source, projects root, handle) stay in their
[user config](../README.md#configuration), which `ade init` writes for them.

| | Manifest (`.ade.toml`) | User config (`~/.config/ade/config.toml`) |
|---|---|---|
| Shared | yes, committed in git | never |
| Holds | tracker, repos, labels, iterations, conventions, tasks, workspaces | identity, forges and token *sources*, root, AI, budgets |
| Edited by | the team, through review | each person |

All examples below are synthetic (`acme`, `example.com`).

## Where it lives

Commit it to the **tracker repository** (the project that holds the issues the team plans in):

```
acme/tracker
└── .ade.toml
```

Teammates register it by git source, which ADE keeps current on every `ade update` (shallow fetch of the file):

```sh
ade project add 'git+https://gitlab.example.com/acme/tracker.git#.ade.toml'
```

Other sources work too: a local path, or a plain `https://` URL to the raw file. A manifest can be moved
later without touching anyone's clone; they re-add the new source.

For a new teammate the whole setup is one command; it reads the forge name from the manifest:

```sh
export GITLAB_TOKEN=...        # a personal access token with read_api, api (to write), read_repository
ade init --yes --forge gitlab --host gitlab.example.com --token-env GITLAB_TOKEN \
    --project 'git+https://gitlab.example.com/acme/tracker.git#.ade.toml'
```

## The `forge` key is a local name

`forge = "work"` does not say which host the team uses; it names an entry under `[forges.work]` in each
person's user config. That keeps the manifest portable (one person's `work` can be a self-hosted GitLab over
HTTPS, another's the same host over SSH) but means **everyone must use the same name**. `ade init` takes the
name from the manifest, so a teammate never types it. If you must add a second forge by hand, name it the same
as the manifest says.

## Minimal manifest

```toml
name  = "acme"                 # path-safe: letters, digits, . _ -
forge = "work"                 # key into the user config's [forges]

[tracker]
project = "acme/tracker"       # where the planning issues live

[repos.api]
path = "acme/api"
app  = ["api"]                 # issues labelled app::api route here

[repos.web]
path     = "acme/web"
app      = ["web"]
requires = ["api"]             # checkout dependency: web work also gets an api tree
```

`tracker.project` and `repos.*.path` are matched without regard to case, as GitLab and GitHub treat paths: `acme/Tracker` finds the issues the forge reports under `acme/tracker`. A renamed project is not followed: write its new path.

## Conventions teams usually set

### Labels

Three independent facets, each a pattern containing `{value}`. ADE derives the rest from the forge.

```toml
[labels.type]
pattern = "type::{value}"      # story, bug, ... shown on every row and used for filters

[labels.app]
pattern = "app::{value}"       # routes a tracker issue to the repos whose `app` lists the value

[labels.workflow]
pattern = "workflow::{value}"  # the board column
stage   = { started = "in progress", draft = "in progress", review = "in review", merged = "done" }
sync    = "auto"               # auto | ask | off (unset means ask)
done    = "done"               # optional, see below
```

- `type` and `app` missing on an issue puts it in the **needs triage** filter.
- `workflow.stage` maps the stage ADE *derives* from forge facts (child issue, branch, MR, CI, approvals) to your
  board column names. `sync` decides who moves the label. Unset means `ask`, so a manifest that never mentions
  it does not change a shared board on its own. Every move is recorded in the audit log.
  - `auto`: ADE moves the label when the derived stage changes (and removes the old one), on every sync and in
    `ade start`. Pass `--no-move-label` to `ade start` to skip the move once.
  - `ask`: ADE moves the label only when you confirm. `ade issue stage <ref>` (or `m` on the item in Home) shows the
    move and applies it on a yes, whenever a sync has reported the label as behind. `ade start` moves it with
    `--move-label`, and the start dialog has a checkbox (key `l`). Without that, `ade start` and `ade start --dry-run` print the label they
    would set. A background sync never moves the label: it lists each stage change as a warning in `ade sync` and
    in the inbox, naming the label and the item. Set the label on the board, or set `sync = "auto"`.
  - `off`: ADE never moves the label; the board column only shows as drift.
  `ade start --dry-run` lists the label move as a forge write when it would run. When it would not, a note
  says why: `ask` without `--move-label`, `off`, `--no-move-label`, or a label already further along. Browse mode
  and a manifest that maps no `started` stage never touch the label and print no note.
- `workflow.done`: some teams leave sprint work open until the sprint review and mark it finished with a label.
  With `done = "done"`, an open tracker issue carrying that value (and no open MR) counts as done and is never
  nagged to close. Leave it out if your team closes issues when work finishes.

On GitHub the same patterns apply to labels (`type:{value}` is a common spelling since `::` scoped labels are a
GitLab idiom); nothing about the pattern is GitLab specific.

### Iterations (sprints)

```toml
[tracker]
iterations = { source = "gitlab-iterations", cadence = "Delivery" }
```

| `source` | Use when | Extra keys |
|---|---|---|
| `auto` | GitLab iterations, falling back to milestones when the group has none (Free tier) | |
| `gitlab-iterations` | GitLab Premium iterations | `cadence` (title filter when the group has several) |
| `milestones` | GitLab Free, or teams that use milestones as sprints | |
| `labels` | sprints are labels such as `Sprint::42` | `pattern`, `start` (day 1 of sprint 1), `length` (`2w`, `14d`) |
| `github-project` | GitHub Projects (v2) iteration field | |
| `cadence` | GitLab iterations of one named cadence | `cadence` |

`overlap` (default `1`) is how many working days around a boundary also show the adjacent sprint. Working days
come from each person's `user.workdays` and `user.holidays`.

A tracker in a personal (user) namespace has no group, so no iterations, cadences or epics: sprints are the tracker
project's milestones. `auto` and `milestones` read them; `gitlab-iterations` and `cadence` fail with an error saying
iterations need a group. Weight and approval rules are read from the tracker project.

```toml
[tracker]
iterations = { source = "labels", pattern = "Sprint::{n}", start = "2026-01-05", length = "2w", overlap = 1 }
```

`ade issue move <ref>` (or `>` in the dashboard) carries an issue into the next sprint, explicitly and audited as
`forge.issue.sprint`: it sets the iteration for `gitlab-iterations`/`cadence`, the milestone for `milestones`, and for
`labels` removes the old sprint label and adds the new one. ADE creates no sprint: without a next one the command says
what to create (the next milestone, the cadence's next iteration, or the next `pattern` label). `github-project`
iterations cannot be written. The project lead closes issues; ADE never bulk-closes.

### Weight (story points)

```toml
[tracker]
weight = { source = "auto" }
```

| `source` | Meaning |
|---|---|
| `auto` | the forge's weight field when the issue has one, else the `weight::{value}` label |
| `gitlab` | the issue `weight` field (GitLab Premium) |
| `label` | `pattern = "weight::{value}"`; the largest matching label wins |
| `github-field` | `field = "Estimate"`, a number field on the GitHub project |
| `none` | no weights |

An issue without a weight is **unweighted**, never zero, and appears in the needs-triage filter.

ADE never re-weights silently. `ade issue weight <ref> <n|none>` (or `=` in the dashboard) is the explicit, audited way: it writes the weight field where `source` is `gitlab`, or `auto` and the forge licenses it, and otherwise swaps the `pattern` label, removing every old weight label explicitly. `github-field` and `none` cannot be written. The child issue start work made follows unless `--no-child`. `ade ai classify` suggests a weight from the closed issues of the same type and app that share a title word, with no model call.

### Starting work

```toml
[conventions]
branch      = "{child_iid}-{slug}"       # e.g. 412-rate-limit-export
child_title = "{parent_title}"
child_body  = "templates/child.md"       # relative to the manifest
link        = ["relates_to", "description"]
child_issue = "auto"                      # auto | always | never
child_type  = "task"                      # task | issue; GitLab only (GitHub uses sub-issues)
mr          = { create = "ask", template = "Default", template_project = "acme/templates", draft = true, closes = "child", mention = "parent", reviewer_group = "acme/reviewers", squash = true, remove_source_branch = true }
```

- `child_issue`: `auto` creates a child in the code repo when the tracker is a different project, and none
  when the issue already lives in the code repo. `always` / `never` force it. The child carries a `Parent:`
  reference in its description and is tied to the tracker issue (a task under it in the hierarchy on GitLab,
  a native sub-issue on GitHub). Reading accepts the hierarchy, the `Parent:` line and a `relates_to` link,
  so older data still resolves.
- `child_type`: what the child is where the forge has tasks (GitLab); `task` (the default) or `issue`. GitHub
  keeps sub-issues whatever it says.
  - On GitLab the child is a **task** created in the code repo (`issue_type=task`) and placed under the tracker
    issue in GitLab's work item hierarchy (GraphQL `workItemUpdate`), where the instance has one. GitLab nests
    a task under an issue across projects, and refuses a parent that is already linked to the child, so ADE
    writes no `relates_to` link for a task it places: the hierarchy replaces it. If the parent write is
    refused or fails, ADE links the task `relates_to` the tracker issue instead and says so in a note; the
    `Parent:` line stays either way. Every start tries again, since GitLab decides by the two work items'
    types and another tracker issue may nest. Before warning, ADE reads the hierarchy back, so a child that
    is under the tracker issue is never reported as not placed.
  - With `child_type = "issue"` the child is a plain issue, linked `relates_to` the tracker issue and carrying
    the `Parent:` line; ADE still tries the hierarchy, which GitLab refuses for an issue under an issue (a
    note, tried again on every start).
  - To decide which tracker issue a code-repo issue belongs to, ADE asks in this order: the hierarchy parent
    (GraphQL, skipped silently where the instance or forge has none), the `Parent:` line, then a `relates_to`
    link from the child to a tracker issue. The hierarchy is read for every code-repo issue ADE lists, so a
    closed child or a teammate's keeps its place under the tracker issue; links are read only for your open
    issues. If the hierarchy read fails for another reason, ADE keeps the parents of the last sync and warns.
    The tracker issue is fetched even if it is not assigned to you and is outside the sprint window, and the
    child shows under it as one My work entry; the entry counts as yours while an open child is. A tracker
    issue that is closed is not listed, so its open child of yours is its own entry. A code-repo issue with no
    parent from any of these is its own entry.
- `mr.create`: `ask` (default), `always`, `never`. `mr.draft` opens the MR as a draft; leave it out (or set `true`) for a draft MR, `false` to open it ready for review. `mr.closes = "child"`
  puts `Closes #<child>` in the MR body; `mr.mention = "parent"` references the tracker issue.
- `mr.template`: the template name in the repo's MR template directory (GitLab
  `.gitlab/merge_request_templates/<name>.md`, GitHub `.github/pull_request_template.md`). ADE shows the
  rendered body, and lists any quick actions in it (`/assign`, `/label`, ...) so they can be kept or stripped
  before anything is sent.
- `mr.template_project`: a project that holds the team's MR templates, so each repo does not need its own copy
  (`acme/templates`, the full path with its group). ADE reads its MR template directory (as above:
  `.gitlab/merge_request_templates/*.md` on GitLab) from its default branch and offers those templates to every
  repo, alongside the repo's own. A repo's own template of the same name wins. `mr.template` and `--template`
  pick from both. A template project that cannot be read (missing, not visible to your token) is a warning and
  only the repo's own templates are offered. This works on every tier; ADE does not read GitLab's group-level
  "Templates" setting (Premium), so name the same project here.
- `mr.reviewer_group`: the group whose members review the MR, so it does not depend on each repo's template
  carrying `/assign_reviewer @group`. On GitLab it is a group path (`acme/reviewers`, subgroups allowed, no
  leading `@`); ADE reads the group's active direct members and the direct members of groups invited into it
  (members inherited from parent groups are not counted, so `dev/team/approvers` never means everyone in `dev`;
  an invited group your token cannot see is skipped; blocked users, pending invitations and bots are left out),
  drops you, and creates the MR with them as reviewers. GitLab Free keeps one reviewer
  per MR, Premium takes several; ADE does not probe the tier, so on Free GitLab decides which one stays. On
  GitHub it is `org/team-slug`, the org must be the repository's owner, and ADE requests the team after the
  pull request is created (ADE does not read team members there, so the confirm screen names the team
  only). The dry run and the confirm screen show the request ("request review from acme/reviewers: alice, bob (3
  members, you excluded)"), and the `forge.mr.create` audit entry records the group and the usernames. A group
  that cannot be read (missing, not visible, no active members, another GitHub org) is a warning and the MR is
  opened without that request. A template's `/assign_reviewer` keeps working; both apply. An MR that already
  exists is not touched. Without the key nothing changes. A value with whitespace, a leading `@` or an empty path
  segment (`/acme`, `acme//x`) is an error (`conventions.mr.reviewer_group`).
- `mr.squash`, `mr.remove_source_branch`: the team's merge defaults (booleans; unset is `false`, as today). They
  tick `s` squash and `d` delete the source branch when the MR page's merge dialog (`m`) opens, and are the defaults
  of `ade mr merge --squash` and `--remove-source-branch`; the dialog's keys and a flag you pass (`--squash=false`)
  still win. They apply to an MR ADE has synced (the sync cache finds the owning item and its project). Merge
  when the pipeline succeeds is never a team default.
- `commit_prefix`: a prefix for the first commit of the MR (and a squash merge message), e.g.
  `"GL-{parent}"`. See [Commit prefix](#commit-prefix).
- `commit_prefix_hook`: `true` installs ADE's commit-msg hook into each worktree start work makes, so your own
  first commit of the MR gets the prefix too (needs `commit_prefix`). Default `false`. See
  [Commit prefix](#commit-prefix).

### Commit prefix

```toml
[conventions]
commit_prefix = "GL-{parent}"   # GL-412 Rate-limit the export endpoint
```

Placeholders: `{parent}` is the tracker issue's iid, `{child}` the child issue's iid in the code repo
(when the item has none there: the branch's leading number, else the parent's) and `{project}` the ADE project
name. The branch's leading number is the run of digits at the start of the branch name when it ends the name or is
followed by `-`, `_`, `/` or `.` (`57-fix-export`, `57_fix`, `57/fix` and `57` give 57; `fix-57` and `v2-x` give
none; any leading number counts, so `2024-cleanup` gives 2024). That is the repo issue number a team's history uses
when the MR closes the tracker issue directly (`child_issue = "never"`) or the branch was made by hand. The branch
is the worktree's, the MR's source branch, or the one start work creates. Unknown placeholders, a multi-line value
or leading/trailing whitespace are errors (`conventions.commit_prefix`); ADE adds the separating space itself.
Without the key nothing changes.

Only the **first commit of the MR** carries the prefix, as the ticket reference needs to appear once per MR.

- **Agent commits** (`ade agent push`, the TUI push) get the prefix only when the branch has no commits ahead of
  the MR target yet (`ade.target`; with no target on record the prefix is applied). A message that already starts
  with it is never prefixed twice.
- **Merges** (`ade mr merge`, the MR page `m`): a merge commit is not prefixed, ADE sends GitLab's/GitHub's own
  message. A **squash** message keeps the prefix (`squash_commit_message` = the prefixed MR title): the squash
  commit replaces the MR's commits, so it is the first commit. `--dry-run` and the merge dialog show it. With a
  prefix set and squash off the prefix is not sent: `ade mr merge` warns on stderr and the dialog says so
  (`mr.squash = true` makes squash the default). The
  owning work item is found in the sync cache, so an MR ADE has not synced gets the forge's defaults.
- **GitHub** start work's empty commit is the branch's first commit: `GL-412 Start work: <title>`.

Your own commits are yours: start work and opening a workspace for an item's worktree record two per-worktree
git settings (`extensions.worktreeConfig` is switched on for the repository; in a bare clone `core.bare` moves
into the bare repository's own `config.worktree`, which git requires):

```
ade.parent        = 412          # the tracker issue's iid
ade.commitPrefix  = GL-412       # absent when commit_prefix is not set (a stale value is removed)
ade.target        = main         # the MR's target branch (the default branch, or the --base chosen at start); absent when not known yet
```

**ADE's hook.** `ade ws hook install [worktree]` writes a `commit-msg` hook for one worktree, and
`conventions.commit_prefix_hook = true` does it for every worktree start work makes (`ade adopt` and a workspace
opened for an item's worktree do not: run the command there). The hook reads the keys above, so it prefixes the
first commit you type (`GL-412 Fix export`):

- It prefixes only while HEAD has no commit that `ade.target` lacks, counting against the local target branch and
  `origin/<target>` (whichever exist, so a local target behind origin does not hide the first commit; with no target
  recorded it prefixes), never twice (a message that already starts with the prefix, with or without
  `:`, is left alone), and not a merge, a squashed merge, a revert or a `fixup!` / `squash!` / `amend!` message. An
  empty message stays empty.
- It lives in `<git dir>/ade-hooks/` of the worktree (for a worktree of a bare clone that is
  `<repo>/.bare/worktrees/<name>/ade-hooks/`, removed with the worktree) and is switched on by that worktree's own
  `core.hooksPath` (`git config --worktree`, `extensions.worktreeConfig`). No other worktree and no shared git
  config changes.
- **Your hooks win.** If the hooks directory git would use (the repo's `hooks/`, or a shared `core.hooksPath`)
  already has a `commit-msg`, ADE changes nothing and says where it is: add the prefix there (the sample below), or
  remove it and install again. Since the worktree's own `core.hooksPath` replaces the shared one, the other
  executable hooks of that directory (not `*.sample`) are kept by small forwarding stubs written next to ADE's hook
  that `exec` the original; run the install again after adding a hook there. Everything ADE writes starts its second
  line with `# ade-managed:`; nothing else is touched.
- Running it again is a no-op (or rewrites an older version of the hook). `ade ws hook remove` unsets the worktree's
  `core.hooksPath` (putting back a worktree-level one you had, which install remembers as `ade.prevHooksPath`) and
  deletes only those files. `--dry-run` on both reports without writing; each real change is
  audited as `git.hook.install` / `git.hook.remove`. `ade doctor`'s `commit-prefix` group warns for a worktree with a
  prefix and no hook, with the command to run.

To write your own instead, a `commit-msg` hook (a global `core.hooksPath` one works for every worktree) can use the
keys; `ade.target` is the MR's target branch (written when ADE knows it), so the hook prefixes only while the branch
has no commits beyond it:

```sh
#!/bin/sh
# commit-msg: prepend the ADE commit prefix to the MR's first commit only.
prefix=$(git config --get ade.commitPrefix) || exit 0
[ -n "$prefix" ] || exit 0
target=$(git config --get ade.target) || exit 0
# a commit that neither the target nor origin's has means this is not the first one
refs=""
for ref in "$target" "origin/$target"; do
  git rev-parse -q --verify "$ref^{commit}" >/dev/null 2>&1 && refs="$refs $ref"
done
[ -n "$refs" ] || exit 0
ahead=$(git rev-list --count HEAD --not $refs 2>/dev/null) || exit 0
[ "$ahead" = 0 ] || exit 0
first=$(head -n1 "$1")
case "$first" in
  "$prefix"|"$prefix "*|"$prefix:"*) exit 0 ;;                 # already prefixed
  Merge\ *|fixup!\ *|squash!\ *|amend!\ *|Revert\ *) exit 0 ;;  # merges, autosquash, reverts
esac
printf '%s %s\n' "$prefix" "$(cat "$1")" > "$1.new" && mv "$1.new" "$1"
```

The same keys feed the shell prompt: `ade prompt` prints `ade.commitPrefix` (else `#<ade.parent>`) and the count of items waiting on you without starting git ([setup.md](setup.md#shell-prompt)).

ADE sets `ADE_AGENT_RUN=1` in the environment of every agent it starts (`ade agent plan|run|address`, and the `omp`
pane of the `agent` layout), and not in its own: the push of `ade agent push` is unmarked. A global `pre-push` hook can
use it to refuse an agent's own `git push`:

```sh
#!/bin/sh
# pre-push: refuse pushes made from inside an ADE agent run.
if [ -n "$ADE_AGENT_RUN" ]; then
  echo "pre-push: refused: an agent run may not push (review, then ade agent push)" >&2
  exit 1
fi
```

This is a guardrail, not a sandbox. The agent runs as you and still has the forge token in its environment (only the
read token, when the forge sets one), so it can unset the variable or push some other way. It stops the mistake, not a
determined agent.

## Repos, hooks and run graph

Each repo is cloned to `<root>/<project>/<repo>/`, as a `.bare` clone plus a **baseline worktree named after the
repo's default branch** (`main/`, `develop/`; a `/` in the branch name becomes `-`, so `release/1` is `release-1/`).
Feature worktrees sit beside it, one per work-item branch. `default_branch` on a repo sets that branch; left out, ADE
uses the branch the remote's `HEAD` points at.

```toml
[repos.api]
path           = "acme/api"
default_branch = "develop"               # baseline tree is api/develop/; omit to use the remote's HEAD

[repos.web.hooks]
post_clone    = ["npm ci"]               # once, in the baseline tree after `ade project add`
post_worktree = ["npm ci"]               # every new worktree
install       = ["npm ci"]               # every worktree a workspace uses (services tab, ade ws install)

[repos.api.tasks.dev]
cmd   = "make run"
port  = "auto"
ready = { http = "http://localhost:{port}/healthz", timeout = "60s" }

[repos.web.tasks.dev]
cmd      = "npm run dev -- --port {port}"
port     = "auto"
requires = ["api.dev"]                   # runtime dependency: api is ready first
env      = { API_URL = "http://localhost:{api.dev.port}" }

[groups]
dev = ["web.dev"]

[workspaces]
default = { layout = "code", run = "dev" }
```

`requires` on a repo is a *checkout* dependency; `requires` on a task is a *runtime* dependency. Both graphs are
validated together. Hooks run inside the tree and failures raise notifications. The full reference, including
`services`, `kind = "oneshot"`, ports and templates, is [PLAN.md §2](PLAN.md#2-configuration-core-function-4) and
[§2.1](PLAN.md#21-repo-and-task-dependencies).

`workspaces.<name>.layout` is the layout of the tab ADE opens for a worktree: `code` (a shell in one full-width stack with lazygit, one keystroke away; no editor pane, `ade ws edit` in the shell opens your editor) or `agent` (omp, started with an ADE-generated implement skill that carries the ticket, MR, conventions and your notes, and stops for
review without pushing, next to a stack of lazygit and a shell). `manual` renders exactly the same tab as `code` and is kept only so existing manifests stay valid. No layout shows the item's live overview (`ade item <ref> --watch` still runs standalone). Every layout has the workspace's own tasks of the `run` group below (none starts on its own: a pane waits for Enter; Ctrl-C in a running pane stops it, Enter starts it again). The services it requires start in the background services tab described below.
Each person can override the default with `host.layout` in their own config; `ade start --layout` and `W` on Home
choose per tab. A service runs from the work item's own worktree when it has one in that repo, else from the shared
baseline (default-branch) tree, so `{api.dev.port}` in web's `API_URL` follows the item's api when it has one. See
[PLAN.md §6.6](PLAN.md#66-agents-and-workspaces-core-function-7).

### Install hooks and background services

`hooks.install` is a list of shell commands that make a worktree runnable (`npm ci`, `make deps`). ADE runs them in
each worktree of that repo that a workspace uses (the one it opened, and the trees its required repos and services run
from), inside the repo's dev shell, one after the other; the trees of required repos and services come first, the
workspace's own tree last. With `services = "background"` they run when the workspace first opens, in the first pane
of the workspace's services tab, before any service starts. With `services = "manual"` nothing runs them on open: use
`ade ws up` or `ade ws install <tree> [--force]`. A review tab runs no install.

Start work (`s`, `ade start`) also runs them in each worktree it adds or opens, after every forge write and before the
workspace opens, so the editor or agent starts on an installed tree in every host mode (also `services = "manual"`,
VS Code and code-server). The confirm screen lists the step (`run install hooks in api: npm ci`); `ade start` streams
their output to stderr. A failure fails that step only: the tree is usable, the workspace still opens, the error names
`ade ws install <tree>` to see the output, and the next start runs them again.

ADE remembers a success per worktree, keyed by a hash of the commands, of the content of the lockfiles at the
worktree's root (`package-lock.json`, `pnpm-lock.yaml`, `yarn.lock`, `bun.lockb`, `go.sum`, `Cargo.lock`,
`poetry.lock`, `uv.lock`, `flake.lock`, when present) and of the worktree's creation. The commands run again only
when one of them changes (a pull that updates a lockfile installs again) or you pass `--force`. The dev shell is not
part of the key. A failing command stops that worktree's commands and is reported; ADE keeps no success marker but
records the failure, so every pane waiting for that install stops at once with the reason instead of waiting. The
next `ade ws install` clears the record. Each command is audited as `git.hook` with `hook=install`. `post_clone` and
`post_worktree` are unchanged.

Install commands run with ADE's environment (including any forge token you exported) and inside the worktree's dev
shell (`direnv exec`, `nix develop`), so the branch's own `.envrc` or flake runs when the workspace opens. They come
from the project manifest and have the same trust as `post_worktree` and task `cmd`: ADE asks nothing when the
manifest changes, and the audit log keeps the command text. Only open workspaces of projects you trust.

The first time ADE opens a workspace tab it also creates an unfocused tab named `<tab> · services` (you stay on the
workspace tab). It holds the install pane and one pane per service of the `run` group (requirements running from other
trees and `services.*`), started in dependency order with no "Waiting to run" prompt. Each pane waits for the install of
its worktrees and for every service it requires to be ready. A service some node requires, with a `port` and no
`ready`, counts as ready once its TCP port accepts connections, in its own pane as well as for its dependents; an
explicit `ready` always wins. A `services.*` instance another
workspace already runs is reused: the pane reports `already running (pid N)`, holds it and shows its log. The
workspace's own tasks stay in the workspace tab's strip and start on Enter.

A waiting pane never hangs silently: it prints `still waiting for <node> (<probe>) <time>` every 30 seconds, stops
with the reason when the pane that starts what it waits for failed (crashed, or its `ready` timed out), and gives up
after `--wait-timeout` (default 10 minutes, `ade task run`) with a non-zero exit. A stopped pane shows the reason;
press Enter to run it again.

```toml
[workspaces]
default = { layout = "code", run = "dev", services = "background" }   # or "manual"
```

`services = "manual"` skips the services tab: services and the `services` (start all) pane stay in the strip, each
waiting for Enter, and `ade ws up --no-zellij` still runs the install hooks first. Strip tasks wait for the install
too (`--after-install`): run `ade ws install` or `ade ws up` first, or the pane says so and waits.
### Repo groups

```toml
[repo_groups.frontend]
repos     = ["web", "admin"]
workspace = "acme-frontend"     # optional: <root>/<project>/acme-frontend.code-workspace
```

Repo groups are **display only**: they never change routing, checkouts, the run graph or what `ade start` does (the
run-graph `[groups]` above is a different table). `ade project status` lists repos under their group headings, sorted
by group name, then the repos in no group; a repo may be in several groups; `--json` adds `groups` to each repo and a
`repo_groups` list to the project.

A group with `workspace` also gets a VS Code multi-root workspace file, written by `ade project add` and every
`ade update` when its content changed: one folder per repo of the group, each at its baseline worktree (named after
the default branch) as an absolute path, with the same `settings` as the per-item workspace of `ade vscode workspace`
(`.bare` hidden, git limited to the folders, the `commandsToSkipShell` list). Regeneration keeps the other top-level
keys (extensions, launch) and your own settings. The file carries an `"ade": {"repo_group": "<name>", "file":
"<file name>"}` key; ADE only rewrites or removes a file that has it under that same name, so a file of your own with
that name, or a copy of the generated one saved under another name, is left alone (the first with a warning), and the
file goes away when the group or its `workspace` key does. VS Code allows comments in the file, ADE's merge does not:
a generated file you added comments to is reported and left as it is. A group whose repos are not all cloned yet gets
no file (a warning names the missing baseline) until they are. `ade vscode workspace --group frontend [--open]`
regenerates and prints it by hand.

Validation: every repo of a group must exist and be listed once, `repos` must not be empty, `workspace` must be a
path-safe file name (letters, digits, `.`, `_`, `-`), unique across groups and not the name of a repo, and a group
name uses letters, digits, `_` and `-`.

### Working directory and prepare step of a node

```toml
[repos.web.tasks.dev]
cmd                = "npm run dev -- --port {port}"
dir                = "packages/app"      # run in <worktree>/packages/app
prepare            = "npm ci"            # before the node starts ...
prepare_if_missing = "node_modules"      # ... but only while <dir>/node_modules does not exist
```

**`dir`** is the working directory of a task or service, relative to the root of the worktree it runs in (the project
directory for a `services.*` node, which belongs to no repo). It replaces `cmd = "cd packages/app && …"`. It must be
relative and stay inside that tree: `/abs` and `..` are validation errors, and a `dir` that leaves the tree through a
symlink is refused when the node is planned. `ade task run`, `ade ws up`, `ade services up`, the zellij panes and the
tasks of the VS Code export (`options.cwd`) all run the node there, inside the repo's dev shell (which is still the
worktree's: its `.envrc` or flake stays at the root). A `dir` the worktree does not have (a branch that predates it)
fails that node with the directory named. `{dir}` in `cmd` and `env` stays the worktree root, as `{<repo>.dir}` is;
the process's own cwd is the node's `dir`.

**`prepare`** is a shell command that runs in the node's working directory and dev shell before the node starts, with
the node's environment (`{…}` templates are filled in). Its output leads the node's log (`ade: prepare: <command>`). A
failing prepare fails the node with its last output line, and the command is not started. **`prepare_if_missing`** is a
path relative to the node's working directory: the prepare step runs only while that path does not exist
(`node_modules`, `.venv`, `generated/client.ts`), and without it `prepare` runs on every start. It needs `prepare`, and
like `dir` must stay inside the tree. ADE checks it each time the node *starts*; a node that another workspace already
runs is not prepared again. Each prepare command is audited as `git.hook` with `hook=prepare`.

Which one to use: `hooks.install` is per repo and per worktree, runs once for all of a workspace's trees, is keyed on
lockfiles and makes the services tab wait; use it for what every worktree needs (`npm ci`). `prepare` /
`prepare_if_missing` is per node, looks at the disk at each start and needs no marker, so it also works with
`services = "manual"` and for `ade task run` alone; use it for one node's own setup, in its own subdirectory. They
combine: `hooks.install` installs the repo, `prepare_if_missing` builds a generated directory only one task needs.
Both run commands from the project manifest with the same trust as `cmd` and `post_worktree`.

### Services outside a worktree

`ade services` runs and inspects the nodes of a project without any worktree tab, over each repo's baseline tree (or a
`--with repo=branch` pin). A node is named by its id (`api.dev`, `services.db`), by the bare name of a service (`db`) or
by a group of the manifest. Without names, `up`, `install` and `open` take every `[services.*]` node.

```sh
ade services status                     # the project: every service and every running node, per worktree
ade services status --json              # [{project, services: [{node, declared, state, instances: [...]}]}]
ade services up db api.dev --detach     # install hooks, then start in dependency order; stays up
ade services up stack                   # a group; without --detach it holds the services until Ctrl-C
ade services down [names]               # release the project's hold; stop what no workspace holds
ade services down --force               # also stop instances a worktree's workspace holds, and keep = true ones
ade services open                       # the project's own "<project> · services" zellij tab
```

The instances are the ones workspaces use (one row per node and tree, held by whoever started them), so a service that
a worktree's tab already runs is shared and not started twice, `status` shows who holds it (`held by web/main, project`),
and `ade ws status` lists the same rows. `down` releases only the project-level hold: an instance a workspace still holds
stays up and is listed as `still running … held by …`. `ade services open` creates the same unfocused-pane tab layout as
a workspace's services tab (install pane, then one pane per node, each waiting for the install and what it requires),
named `<project> · services`, runs through `ade task run --project <name>`, and focuses it; with the tab already open it
only focuses it. Outside zellij it says to run `ade services up` instead. With no `--project`, the project is the one the
working directory is in, else the only one.

### Dev shell per repo

```toml
[repos.api]
path     = "acme/api"
devshell = "auto"     # auto | direnv | nix | none
```

`repos.<r>.devshell` decides how ADE runs the editor, omp and shell panes and the tasks and services of that repo:
`direnv` (`direnv exec`, needs an allowed `.envrc`), `nix` (`nix develop` of the repo's flake) or `none`. `auto` (the
default) picks direnv for a repo with an `.envrc`, else `nix develop` for a flake with a `devShell`, else none.
Services that belong to no repo are not wrapped by a repo shell; the [project shell](#project-wide-setup) wraps
them when the project declares `packages`. Details: [setup.md](setup.md#dev-shells-direnv--nix).

### Project-wide setup

Repos with no flake or `.envrc` of their own, a project AGENTS.md: the `[project]` table
holds setup that belongs to the project as a whole.

```toml
[project]
agents   = "AGENTS.md"                                # relative to the manifest: the project's agent guidance
packages = ["nodejs_22", "pnpm", "postgresql_16"]     # nixpkgs attributes on PATH for every repo and service
nixpkgs  = "github:NixOS/nixpkgs/nixos-25.05"         # optional flake ref the packages come from (default "nixpkgs")
```

`ade project add` and every `ade update` generate, in `<root>/<project>/` (not a git tree; repos are the
directories beside them), and only write a file when its content changed:

| Key | Generated | Notes |
|---|---|---|
| `agents` | `AGENTS.md` | the file's content behind a one-line HTML comment (generated by ADE, edit the source). Agent CLIs that read AGENTS.md from parent directories pick it up in every worktree; ADE also adds it to the implement skill ("Project guidance", before the repo's rules) and to agent plan/run prompts. The path must be local (no absolute path, no `..`). It is resolved beside a local manifest, or inside the clone of a `git+…#path` manifest; an `https://` manifest has no file beside it: a warning (also in `ade config check`) and nothing written. |
| `packages`, `nixpkgs` | `.ade/shell` | an executable POSIX sh script: no arguments starts `$SHELL`, otherwise it runs its arguments inside `nix shell <nixpkgs>#<pkg>… --command`. Try it by hand: `~/ade/acme/.ade/shell make test`. Entries must be nixpkgs attribute paths (`[A-Za-z0-9_][A-Za-z0-9_+.-]*`, so no spaces, `#`, quotes or leading `-`). `nixpkgs` must not contain whitespace, `#` or quotes, and must not start with `-` (empty means the registry's `nixpkgs`); `nixpkgs` without `packages` is a warning. |

Removing a key removes its generated file (`AGENTS.md`, `.ade/shell`); a file ADE did not generate is never
overwritten or deleted. ADE runs every pane (editor, omp, shell), every
`ade task run` task and every service of the project through `.ade/shell`, **outermost**: `.ade/shell direnv exec
<dir> argv…`, so a repo's own dev shell wins on conflicts. `[services.*]`, which belong to no repo, get the
project shell too (that is where postgres comes from). Without nix on PATH nothing is wrapped and one warning
says so (`ade project status`, `ade project add`, `ade update`). `ade project status` shows the project-level
parts: the agents file and the shell with its packages. The
names `.ade` and `AGENTS.md` cannot be repo names.

### Team dotfiles

```toml
[dotfiles]
repo    = "git@gitlab.example.com:acme/dotfiles.git"   # the repo the team uses with `coder dotfiles`
branch  = "main"              # optional; default: the repository's default branch
install = "script/setup"      # optional; overrides the install script search
symlink = true                # optional; default true: link the dotfiles when there is no install script
```

`ade setup` and `ade dotfiles` apply the repo the way `coder dotfiles` does, so a team's Coder dotfiles also work
outside Coder. The repo is cloned to `<data dir>/dotfiles/<project>` (a URL on a configured forge host is cloned with
that forge's token; SSH host keys stay checked) and updated on later runs. The clone is ADE-managed: do not edit it.
Each run fetches and moves it to `origin/<branch>` (`branch`, else the remote's default branch), switching branch when
that changed. If it cannot fast-forward (the remote was force-pushed, or something changed the clone), it is reset to
`origin/<branch>` and local commits and edits to tracked files are discarded. When `repo` changes, the old clone is
moved to `<project>.backup-<timestamp>` and the new one cloned. Two URLs are the same repository when host and path
match, whatever the scheme (`ssh` or `https`), user, port, case of the host, trailing `.git` or slash.

Then ADE runs the first of `install.sh`, `install`, `bootstrap.sh`, `bootstrap`, `setup.sh`, `setup`,
`script/install.sh`, `script/install`, `script/bootstrap.sh`, `script/bootstrap`, `script/setup.sh`, `script/setup` that
exists, or the file named by `install`, inside the clone. A script without the executable bit runs through `sh`. It sees `ADE_PROJECT`,
`ADE_ROOT` and `ADE_DOTFILES_DIR`. With no script and `symlink = true`, every top-level entry whose name starts with
`.` is linked into `$HOME`, except `.git*` files other than `.gitconfig`; an existing file is first moved to
`<name>.bak` (`<name>.bak.1`, `<name>.bak.2`, ... when that name is taken; a backup is never overwritten), an existing
link is replaced. Running again changes nothing that is already in place. Symlinking needs an absolute `$HOME`; without
one the project fails instead of writing into the working directory.

The script runs in its own process group with a 10 minute limit; on timeout or cancel the whole group is killed. After
the script exits, ADE stops reading its output after 5 seconds, so a daemon it started cannot hang the run.
`install` must be a path inside the repo; this is checked again when the script runs.

**Security.** The install script is code your team pushes. It runs with your environment, minus the variables named by
`token_env` in your `[forges.*]` config. It still receives everything else: other secrets in your environment,
`SSH_AUTH_SOCK`, and files you can read. Tokens from `token_cmd` are not in its environment.
Treat changes to `[dotfiles]` and to that repo like changes to a CI pipeline. `ade project sync` never runs it; only
`ade setup` and `ade dotfiles` do.

In a Coder workspace (`CODER=true`) whose own dotfiles step already cloned the same URL to
`~/.config/coderv2/dotfiles`, ADE skips the project (`applied by coder`). Each person can change this in the user
config: `[dotfiles] enabled = false` turns it off, `repo` and `branch` replace the manifest's (only for projects that
have a `[dotfiles]` table). `ade doctor` warns when a project has dotfiles that were never applied.

### Self-hosted forge keys (user config, not the manifest)

A manifest names its forge only by local name; where that forge lives is each person's `[forges.<name>]`. For a
self-hosted GitLab (`ade init --host gitlab.example.com/gitlab --ca-file … --ssh-port 2222`) these keys matter:
`url` (a path prefix such as `/gitlab` is kept for https clone URLs and API calls), `ca_file` (PEM bundle trusted for
the API, manifest fetches over https and git over https), `ssh_port` (clone URLs become `ssh://git@host:2222/…`) and
`max_concurrency` (in-flight API requests per forge, default 4). See [setup.md](setup.md#self-hosted-gitlab).

## GitHub example

```toml
name  = "acme-gh"
forge = "personal"

[tracker]
project    = "acme/tracker"
iterations = { source = "github-project" }
weight     = { source = "github-field", field = "Estimate" }

[labels.type]
pattern = "type:{value}"

[labels.app]
pattern = "app:{value}"

[labels.workflow]
pattern = "workflow:{value}"
stage   = { started = "in progress", review = "in review", merged = "done" }

[repos.api]
path = "acme/api"
app  = ["api"]
```

```sh
ade init --yes --forge github --token-cmd 'gh auth token' \
    --project 'git+https://github.com/acme/tracker.git#.ade.toml'
```

## Bootstrapping a manifest

A team lead does not have to write the manifest by hand: `ade project bootstrap` reads an existing forge group
and generates it. It needs a forge entry in your own user config (run `ade init` first); that entry's name
becomes the manifest's `forge` key.

```sh
ade project bootstrap --forge work --group acme --yes --out acme.ade.toml
ade project bootstrap --forge personal --group my-org --match 'side-*' --tracker side-planning
ade project bootstrap --forge work --group acme --publish --dry-run     # preview the merge request
```

| Flag | Meaning |
|---|---|
| `--forge` | entry of your user config; may be left out when there is exactly one |
| `--group` | GitLab group (subgroups included) or GitHub organisation or user |
| `--tracker` | tracker repo, full path or unique name; detected when left out |
| `--name` | project name; defaults to the group's name |
| `--match` | glob on repo names (or paths): include only these repos |
| `--out` | file to write (default `.ade.toml`); `-` prints to stdout |
| `--yes` | never prompt; ambiguities with no sensible default fail naming the flag that settles them |
| `--force` | replace an existing `--out` file, or an existing manifest when publishing |
| `--publish` | open a merge request adding `.ade.toml` to the tracker repo (a forge write, audited) |
| `--dry-run` | write nothing, local or forge; print the manifest and what `--publish` would do |
| `--json` | machine-readable result: manifest text, repos, skipped repos, notes, warnings, publish plan |

In a terminal it asks about what it cannot settle (which repo is the tracker, which iteration cadence); with
`--yes` or without a terminal it never prompts. Everything is read through the forge API: nothing is cloned.

**What it detects** (and only states what it found; the rest is left as a comment):

- **Repos:** the group's repos, archived ones skipped. A name prefix shared by every repo (`acme-api`,
  `acme-web`, `acme-tracker`) is dropped from the `[repos.<name>]` keys.
- **Single-repo projects:** the tracker repo also gets a `[repos.<name>] path = "<tracker>"` table, with the
  tasks its root files give, when no other repo is included (`--match` keeps only it, or the group has no other),
  or when its root has `go.mod`, `package.json`, a `Makefile`, `Procfile`, `flake.nix` or compose file. A tracker
  with none of those, next to other repos, stays only the tracker. With `child_issue = "auto"`, start work then
  makes no child issue for such a repo: the tracker issue is the work item and the merge request closes it.
  A manifest with exactly one repo also needs no `--repo`: `ade start` and the dashboard's start dialog use it
  when no app label routes the issue elsewhere.
- **Tracker:** `--tracker`, else the repo whose recent issues carry the most app-like labels, else the one named
  `tracker`, `issues` or `planning`. When these disagree or tie it asks, or fails under `--yes`.
- **Label patterns:** scoped labels with `::`, `:` or `/` separators. The facet is read from the scope name:
  `type` (also `kind`), `app` (`area`, `component`, `service`), `workflow` (`status`, `state`, `stage`) and
  `weight` (`points`, `estimate`; values must be numbers). The spelling used on the most issues wins.
- **Workflow stages:** by value name. `in progress` / `doing` / `wip` is `started` and `draft`; anything with
  `review` is `review`; `done` / `closed` / `shipped` is `merged` and also `labels.workflow.done`. `blocked` is
  left unmapped (ADE already reads it as blocked), as are values like `backlog`.
- **App values:** a repo takes the app-label values equal to its name, else containing or contained in it,
  else its own name (with a comment saying it is a guess).
- **Iterations:** GitLab iterations when the group licenses them and has some (`cadence` is set when there are
  several; the one with the most iterations is the default), otherwise milestones, otherwise `auto`. On GitHub:
  the tracker repo's milestones.
- **Weight:** the GitLab weight field when the group licenses it and issues use it, else a `weight` label
  pattern, else `none`.
- **Tasks:** from each repo's root files at the default branch. `go.mod` gives `go test ./...` (and `go run .`
  when there is a root `main.go`), `package.json` gives its `dev`, `test`, `build` and `lint` scripts through the
  package manager the lockfile names, `Makefile` gives `dev`/`run`/`serve`/`start`, `test`, `build` and `lint`
  targets, and a `Procfile` gives one service per process (`$PORT` in the command sets `port = "auto"` and
  `PORT = "{port}"`). A `flake.nix` with a `devShell` wraps every command in `nix develop -c`. When two files
  offer the same task name, the order is Procfile, `package.json`, `Makefile`, `go.mod`. Docker compose services
  and `package.json` install hooks are only mentioned in comments, and no `ready` probe is guessed.
- **Conventions:** `child_issue = "auto"`, plus a comment naming the repos' MR templates.

What it cannot know stays a comment: `requires` between repos, `ready` probes, hooks, services and any
`conventions` beyond `child_issue`. Read the generated comments, adjust, and commit the file to the tracker repo.

It validates the result exactly as `ade config check` would and refuses to write an invalid manifest. An existing
file is never replaced without `--force`; a file that already holds exactly the manifest this run generates is left
alone, so repeating a command is safe. (The output is deterministic: it changes only when the forge does.)

**Publishing.** `--publish` creates the branch `ade/bootstrap-manifest` on the tracker repo, commits `.ade.toml`
to it and opens a merge request into the default branch. It is idempotent: an identical file is not committed
again, and an open merge request for the branch is reused (so editing the draft and publishing again updates the
same request). If the default branch already has a different `.ade.toml`, publishing refuses unless `--force`;
if it has the identical one, there is nothing to do. In a terminal the plan is shown and confirmed before anything
is written. The three writes (`forge.branch.create`, `forge.file.commit`, `forge.mr.create`) land in the audit log;
`--dry-run` shows the plan and the request body.

Next steps, which the command also prints: try the file locally with `ade init --project <file>` (or
`ade project add <file>`), and once it is merged, teammates use
`ade init --yes --forge <kind> --token-env <VAR> --project 'git+<host>/<tracker>.git#.ade.toml'`.

## Local overrides and the JSON Schema

A `*.local.toml` beside a manifest (`acme.ade.toml` → `acme.ade.local.toml`) holds per-machine changes that are never shared, e.g. a clone URL or a fixed port. It is merged over the manifest before validation: tables merge key by key (so `[repos.api]` can change one key and keep the rest), every other value, arrays included, replaces the base. A manifest fetched from `git+…` or `https://…` has no file beside it, so its override lives in ADE's config directory under the manifest's file name (`~/.config/ade/acme.ade.local.toml`). `ade config check` names the override it applied, and `ade project add` / `ade update` store the merged manifest in the project snapshot.

`ade config schema --manifest` prints a JSON Schema of the manifest (`docs/schema/manifest.schema.json`), for completion and typo detection in taplo or VS Code Even Better TOML. `ade project bootstrap` writes `#:schema https://raw.githubusercontent.com/coredev-uk/ade/main/docs/schema/manifest.schema.json` as the first line (the release tag instead of `main` in a release build); add the same line by hand to an existing manifest.

## Checking a manifest

```sh
ade config check                 # validates the user config and every registered manifest
ade config check --manifest acme.ade.toml   # only this file, no fetching; works before any user config exists
ade doctor --probe               # read-only: confirms the forge exposes what the manifest relies on
```

Without a user config (a team lead's draft, a CDE image build), `--manifest` checks everything except the
`forge` name, which only a user config can resolve: it is reported as a warning and the check still passes.

`ade config check` reports unknown keys, cross-references that do not resolve, dependency cycles and bad enum
values with the path of the offending key. A manifest that fails validation is rejected before ADE touches the
disk, and an already registered project keeps running on its last good copy until the fix is pulled.

## Changing a shared manifest

Treat it like code: change it by merge request in the tracker repo. Teammates pick the change up on their next
`ade update` (at startup, or on the `update.interval`). A change that renames a repo is not applied to existing
clones: the old directory stays on disk, flagged as "not in manifest anymore".
