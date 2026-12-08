package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/opspresso/romty/internal/gitrepo"
	"github.com/opspresso/romty/internal/model"
	"github.com/opspresso/romty/internal/testutil"
)

// alphaWorkspaceSnapshot holds one workspace, alpha, with tabs.
func alphaWorkspaceSnapshot(tabs []model.Tab) (model.Snapshot, model.Workspace) {
	workspace := model.Workspace{
		ID: "workspace-1", RootID: "root-1", Name: "alpha", Path: "/projects/alpha",
	}
	return projectsSnapshot([]model.WorkspaceView{{Workspace: workspace, Tabs: tabs}}), workspace
}

func workspaceActionIndexFor(t *testing.T, value dashboard, action workspaceAction) int {
	t.Helper()
	for index, choice := range value.workspaceActionChoices() {
		if choice.action == action {
			return index
		}
	}
	t.Fatalf("workspace action %d is missing", action)
	return 0
}

// runWorkspaceAction opens the actions for the selected workspace with F8 and
// runs action with Enter.
func runWorkspaceAction(t *testing.T, value dashboard, action workspaceAction) (dashboard, tea.Cmd) {
	t.Helper()
	send(&value, key(tea.KeyF8, ""))
	value.palette.index = workspaceActionIndexFor(t, value, action)
	command := send(&value, key(tea.KeyEnter, ""))
	return value, command
}

func TestWorkspaceActionsStartWithThePrimaryTerminalAction(t *testing.T) {
	running := openTabs(1)
	for _, probe := range []struct {
		name    string
		tabs    []model.Tab
		git     gitrepo.State
		hasGit  bool
		failure string
		want    workspaceAction
	}{
		{name: "running terminal", tabs: running, git: gitrepo.State{Branch: "main", Dirty: true}, hasGit: true, want: workspaceOpenTerminalAction},
		{name: "new terminal", want: workspaceNewTabAction},
		{name: "open terminal", tabs: running, want: workspaceOpenTerminalAction},
		{name: "unreadable root", failure: "not found", want: workspaceRemoveAction},
	} {
		t.Run(probe.name, func(t *testing.T) {
			snapshot, workspace := alphaWorkspaceSnapshot(probe.tabs)
			value := newDashboard(&fakeBackend{}, snapshot)
			value.setNavigation(1)
			target, _ := value.navigationItem()
			target.git, target.hasGit, target.failure = probe.git, probe.hasGit, probe.failure
			value.palette.target = target
			choices := value.workspaceActionChoices()
			if len(choices) == 0 || choices[0].action != probe.want {
				t.Fatalf("first action = %+v, want action %d for %s", choices, probe.want, workspace.Path)
			}
		})
	}
}

func TestWorkspaceActionsExposeEveryGitOperationDirectly(t *testing.T) {
	snapshot, workspace := alphaWorkspaceSnapshot(nil)
	value := newDashboard(&fakeBackend{}, snapshot)
	value.gitStates = map[string]gitrepo.State{workspace.Path: {Branch: "main", Dirty: true}}
	value.setNavigation(1)
	command := send(&value, key(tea.KeyF8, ""))
	if command != nil || value.modal != workspaceActionsModal || value.palette.target.workspace.Path != workspace.Path {
		t.Fatalf("F8 = (command %v, modal %v, target %q)", command, value.modal, value.palette.target.workspace.Path)
	}

	popup, _, _ := value.workspaceActionPopup(100, 30)
	plain := ansi.Strip(strings.Join(popup, "\n"))
	for _, label := range []string{"FILES", "All files", "File changes", "GIT", "Status", "Fetch", "Pull", "Push", "Switch branch", "Delete workspace"} {
		if !strings.Contains(plain, label) {
			t.Fatalf("workspace actions do not contain %q:\n%s", label, plain)
		}
	}
	// Sections are introduced by headings; only removal is set apart by a
	// rule.
	dividers := 0
	for line := range strings.SplitSeq(plain, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "│─") {
			dividers++
		}
	}
	if dividers != 1 {
		t.Fatalf("workspace actions have %d rules, want one before removal:\n%s", dividers, plain)
	}
}

func TestWorkspacePullLeavesPaletteUsableAndRetainsResult(t *testing.T) {
	snapshot, workspace := alphaWorkspaceSnapshot(nil)
	value := newDashboard(&fakeBackend{}, snapshot)
	value.gitStates = map[string]gitrepo.State{workspace.Path: {Branch: "main"}}
	value.setNavigation(1)
	// The letter the palette shows beside Pull runs it.
	send(&value, key(tea.KeyF8, ""))
	command := send(&value, key('p', "p"))
	if command == nil || value.modal != noModal || !value.pullRun.pending || value.pullRun.action != gitPullAction ||
		value.pullRun.target.Path != workspace.Path {
		t.Fatalf("Git pull = (command %v, modal %v, pending %v, action %v, target %q)",
			command, value.modal, value.pullRun.pending, value.pullRun.action, value.pullRun.target.Path)
	}
	send(&value, key(tea.KeyF8, ""))
	if value.modal != workspaceActionsModal {
		t.Fatal("pending pull blocked workspace actions")
	}
	if duplicate := send(&value, key('p', "p")); duplicate != nil || !value.pullRun.pending {
		t.Fatal("duplicate pull started")
	}
	send(&value, key(tea.KeyF8, ""))
	value.palette.index = workspaceActionIndexFor(t, value, workspaceRemoveAction)
	send(&value, gitActionMsg{path: workspace.Path, action: gitPullAction, output: "Already up to date."})
	if value.modal != workspaceActionsModal {
		t.Fatal("completion interrupted workspace actions")
	}
	if value.workspaceActionChoices()[value.palette.index].action != workspaceRemoveAction {
		t.Fatal("completion moved the palette selection")
	}
	send(&value, key('r', "r"))
	if value.modal != gitActionsModal || value.gitRun.output != "Already up to date." {
		t.Fatal("missing pull result")
	}
	send(&value, key(tea.KeyEnter, ""))
	if value.modal != workspaceActionsModal || value.gitRun.complete {
		t.Fatalf("Git result returned to modal %v with complete=%v, want workspace actions", value.modal, value.gitRun.complete)
	}
}

func TestBackgroundPullUpdatesWorktreeWhilePaletteIsOpen(t *testing.T) {
	for _, shortcut := range []string{"p", "v"} {
		t.Run(shortcut, func(t *testing.T) {
			base := t.TempDir()
			source := filepath.Join(base, "source")
			root := filepath.Join(base, "projects")
			workspacePath := filepath.Join(root, "alpha")
			testutil.RunGit(t, "init", "--initial-branch=main", source)
			testutil.WriteFile(t, source, "file", "old")
			testutil.RunGit(t, "-C", source, "add", "file")
			testutil.RunGit(t, "-C", source, "commit", "-m", "initial")
			testutil.RunGit(t, "clone", source, workspacePath)
			testutil.WriteFile(t, source, "file", "updated")
			testutil.RunGit(t, "-C", source, "commit", "-am", "update")

			snapshot, _ := alphaWorkspaceSnapshot(nil)
			snapshot.Roots[0].Root.Path = root
			snapshot.Roots[0].Directories[0].Workspace.Path = workspacePath
			value := newDashboard(&fakeBackend{}, snapshot)
			value.agentAnimationPending = true // An outstanding tick keeps the command under test separate.
			value.gitStates = repositoryStates(snapshot.Roots[0].Directories)
			if shortcut == "p" {
				value.setNavigation(1)
			} else {
				value.setNavigation(0)
			}
			send(&value, key(tea.KeyF8, ""))
			command := send(&value, key(rune(shortcut[0]), shortcut))
			defer value.pullRun.stop()
			if command == nil || value.modal != noModal {
				t.Fatal("pull did not start in background")
			}
			send(&value, key(tea.KeyF8, ""))
			for value.pullRun.pending {
				if command == nil {
					t.Fatal("pull stopped before completion")
				}
				command = send(&value, command())
			}
			if value.modal != workspaceActionsModal {
				t.Fatal("pull interrupted open palette")
			}
			send(&value, key('r', "r"))
			data, err := os.ReadFile(filepath.Join(workspacePath, "file"))
			if err != nil || string(data) != "updated" || value.modal != gitActionsModal || value.gitRun.err != "" || value.gitRun.output == "" {
				t.Fatalf("pull result = %q, %v, modal %v, output %q, error %q", data, err, value.modal, value.gitRun.output, value.gitRun.err)
			}
		})
	}
}

func TestRootActionsRunPullChildrenWithoutRootGit(t *testing.T) {
	value := newDashboard(&fakeBackend{}, projectsSnapshot(nil))
	value.setNavigation(0)
	send(&value, key(tea.KeyF8, ""))
	command := send(&value, key('v', "v"))
	if command == nil || value.modal != noModal || !value.pullRun.pending || value.pullRun.action != gitrepo.ActionPullChildren || value.pullRun.target.Path != projectsRoot.Path {
		t.Fatalf("root pull = (command %v, modal %v, run %+v)", command, value.modal, value.pullRun)
	}
	value.pullRun.stop()
}

func TestRootPullShowsTheRepositoryInProgress(t *testing.T) {
	value := newDashboard(&fakeBackend{}, projectsSnapshot(nil))
	value.setNavigation(0)
	send(&value, key(tea.KeyF8, ""))
	send(&value, key('v', "v"))
	value.pullRun.stop()
	updates := make(chan tea.Msg, 1)
	command := send(&value, pullChildrenProgressMsg{path: projectsRoot.Path, name: "alpha", index: 2, total: 5, updates: updates})
	rendered := ansi.Strip(value.render())
	if !strings.Contains(rendered, "Pull child repositories in projects · alpha (2/5)") {
		t.Fatalf("root pull progress is not shown:\n%s", rendered)
	}
	result := gitActionMsg{path: projectsRoot.Path, action: gitrepo.ActionPullChildren, output: "done"}
	updates <- result
	if command == nil || command() != tea.Msg(result) {
		t.Fatal("progress did not wait for the next root pull update")
	}
	send(&value, result)
	if value.pullRun.pending || !value.pullRun.complete || value.pullRun.output != "done" {
		t.Fatalf("root pull result = %+v", value.pullRun)
	}
}

func TestWorkspaceActionsRunTerminalAndFileCommands(t *testing.T) {
	t.Run("new tab", func(t *testing.T) {
		snapshot, _ := alphaWorkspaceSnapshot(nil)
		value := newDashboard(&fakeBackend{}, snapshot)
		value.setNavigation(1)
		value, command := runWorkspaceAction(t, value, workspaceNewTabAction)
		if command == nil || value.modal != noModal || value.tabIndex != 0 {
			t.Fatalf("new tab = (command %v, modal %v, tab %d)", command, value.modal, value.tabIndex)
		}
	})

	t.Run("open terminal", func(t *testing.T) {
		tabs := openTabs(1)
		snapshot, _ := alphaWorkspaceSnapshot(tabs)
		value := newDashboard(&fakeBackend{}, snapshot)
		value.setNavigation(1)
		value, command := runWorkspaceAction(t, value, workspaceOpenTerminalAction)
		if command == nil || value.modal != noModal || value.tabIndex != 0 {
			t.Fatalf("open terminal = (command %v, modal %v, tab %d)", command, value.modal, value.tabIndex)
		}
	})

	t.Run("close tab", func(t *testing.T) {
		tabs := openTabs(2)
		snapshot, _ := alphaWorkspaceSnapshot(tabs)
		value := newDashboard(&fakeBackend{}, snapshot)
		value.setNavigation(1)
		value.tabIndex = 1
		value, command := runWorkspaceAction(t, value, workspaceCloseTabAction)
		if command != nil || value.modal != closeTabModal || value.closeTabTarget.ID != tabs[1].ID {
			t.Fatalf("close tab = (command %v, modal %v, target %q)", command, value.modal, value.closeTabTarget.ID)
		}
	})

	t.Run("no tab to close", func(t *testing.T) {
		snapshot, _ := alphaWorkspaceSnapshot(nil)
		value := newDashboard(&fakeBackend{}, snapshot)
		value.setNavigation(1)
		send(&value, key(tea.KeyF8, ""))
		for _, choice := range value.workspaceActionChoices() {
			if choice.action == workspaceCloseTabAction {
				t.Fatalf("actions = %+v, want no close entry without a running terminal",
					value.workspaceActionChoices())
			}
		}
	})

	t.Run("file changes", func(t *testing.T) {
		snapshot, workspace := alphaWorkspaceSnapshot(nil)
		value := newDashboard(&fakeBackend{}, snapshot)
		value.gitStates = map[string]gitrepo.State{workspace.Path: {Branch: "main", Dirty: true}}
		value.setNavigation(1)
		value, command := runWorkspaceAction(t, value, workspaceFileChangesAction)
		if command == nil || value.modal != noModal || !value.fileView.active || value.fileView.target.Path != workspace.Path {
			t.Fatalf("file changes = (command %v, modal %v, active %v, target %q)",
				command, value.modal, value.fileView.active, value.fileView.target.Path)
		}
	})

	t.Run("all files", func(t *testing.T) {
		snapshot, workspace := alphaWorkspaceSnapshot(nil)
		value := newDashboard(&fakeBackend{}, snapshot)
		value.setNavigation(1)
		value, command := runWorkspaceAction(t, value, workspaceAllFilesAction)
		if command == nil || value.modal != noModal || !value.fileView.active ||
			value.fileView.mode != allFilesView || value.fileView.target.Path != workspace.Path {
			t.Fatalf("all files = (command %v, modal %v, state %#v)", command, value.modal, value.fileView)
		}
	})
}

func TestWorkspaceActionsOpenRemovalConfirmationForCapturedTarget(t *testing.T) {
	snapshot, workspace := alphaWorkspaceSnapshot(nil)
	value := newDashboard(&fakeBackend{}, snapshot)
	value.setNavigation(1)
	value, command := runWorkspaceAction(t, value, workspaceRemoveAction)
	if command != nil || value.modal != removeSelectionModal || value.removeTarget.workspace.Path != workspace.Path {
		t.Fatalf("remove action = (command %v, modal %v, target %q)", command, value.modal, value.removeTarget.workspace.Path)
	}
}

func TestDashboardRightClickOpensActionsForThePointedWorkspace(t *testing.T) {
	snapshot, workspace := alphaWorkspaceSnapshot(nil)
	value := newDashboard(&fakeBackend{}, snapshot)
	value.width, value.height = 120, 30

	command := send(&value, tea.MouseClickMsg{X: 2, Y: 3, Button: tea.MouseRight})
	if command != nil || value.modal != workspaceActionsModal || value.navIndex != 1 ||
		value.palette.target.workspace.Path != workspace.Path {
		t.Fatalf("right click = (command %v, modal %v, index %d, target %q)",
			command, value.modal, value.navIndex, value.palette.target.workspace.Path)
	}

	popup, left, top := value.workspaceActionPopup(value.width, value.dimensions().bodyHeight)
	if left != 2 || top != 3 || len(popup) == 0 {
		t.Fatalf("popup anchor = (%d, %d), want the click at (2, 3)", left, top)
	}
	// The first row is the TERMINAL heading, which takes no pointer.
	send(&value, tea.MouseMotionMsg{X: left + 1, Y: top + 1})
	if value.hover.kind == hoverWorkspaceAction {
		t.Fatalf("heading hover = %#v, want none", value.hover)
	}
	send(&value, tea.MouseMotionMsg{X: left + 1, Y: top + 2})
	if value.hover.kind != hoverWorkspaceAction || value.hover.index != 0 {
		t.Fatalf("workspace action hover = %#v, want the first choice", value.hover)
	}
	command = send(&value, tea.MouseClickMsg{
		X: left + 1, Y: top + 2, Button: tea.MouseLeft,
	})
	if command == nil || value.modal != noModal {
		t.Fatalf("first action click = (command %v, modal %v), want new tab", command, value.modal)
	}
}

func TestWorkspaceActionsWindowACompactScreen(t *testing.T) {
	tabs := openTabs(1)
	snapshot, workspace := alphaWorkspaceSnapshot(tabs)
	value := newDashboard(&fakeBackend{}, snapshot)
	value.width, value.height = 80, 10
	value.gitStates = map[string]gitrepo.State{workspace.Path: {Branch: "main"}}
	value.setNavigation(1)
	send(&value, key(tea.KeyF8, ""))

	send(&value, key(tea.KeyEnd, ""))
	popup, _, _ := value.workspaceActionPopup(value.width, value.dimensions().bodyHeight)
	rendered := ansi.Strip(strings.Join(popup, "\n"))
	if value.palette.offset == 0 || !strings.Contains(rendered, "Delete workspace") ||
		len(popup) > value.dimensions().bodyHeight {
		t.Fatalf("compact workspace actions = (offset %d):\n%s", value.palette.offset, rendered)
	}
}

func TestWorkspaceActionsOverlayOnlyItsPopupRectangle(t *testing.T) {
	snapshot, _ := alphaWorkspaceSnapshot(nil)
	value := newDashboard(&fakeBackend{}, snapshot)
	value.width, value.height = 120, 30
	value.setNavigation(1)
	send(&value, tea.MouseClickMsg{X: 2, Y: 3, Button: tea.MouseRight})

	rendered := strings.Split(ansi.Strip(value.render()), "\n")
	if !strings.Contains(rendered[0], "romty") || !strings.Contains(strings.Join(rendered, "\n"), "Press Enter to open a terminal here") {
		t.Fatalf("context popup hid the dashboard behind it:\n%s", strings.Join(rendered, "\n"))
	}
	if !strings.Contains(rendered[3], "╭") || !strings.Contains(rendered[4], "TERMINAL") || !strings.Contains(rendered[5], "New tab") {
		t.Fatalf("context popup is not anchored at the click:\n%s", strings.Join(rendered, "\n"))
	}
	updated, _ := value.Update(tea.MouseClickMsg{X: 100, Y: 2, Button: tea.MouseLeft})
	if updated.(dashboard).modal != noModal {
		t.Fatal("clicking outside the context popup did not dismiss it")
	}
}

func TestWorkspaceActionsClampThePopupToTheScreen(t *testing.T) {
	snapshot, _ := alphaWorkspaceSnapshot(nil)
	value := newDashboard(&fakeBackend{}, snapshot)
	value.width, value.height = 80, 10
	value.setNavigation(1)
	target, _ := value.navigationItem()
	updated, _ := value.openWorkspaceActionsAt(target, 79, value.dimensions().bodyHeight-1)
	value = updated.(dashboard)

	popup, x, y := value.workspaceActionPopup(value.width, value.dimensions().bodyHeight)
	if len(popup) == 0 || x < 0 || y < 0 || x+ansi.StringWidth(popup[0]) > value.width ||
		y+len(popup) > value.dimensions().bodyHeight {
		t.Fatalf("clamped popup = (x %d, y %d, width %d, height %d) in %dx%d",
			x, y, ansi.StringWidth(popup[0]), len(popup), value.width, value.dimensions().bodyHeight)
	}
}

// Selecting a workspace with no running terminal, by click or Enter, asks
// which session to open instead of starting a shell: a new one, or one of
// its closed sessions, newest first. Picking a closed one reopens it.
func TestSelectingAnIdleWorkspaceOffersItsClosedSessions(t *testing.T) {
	snapshot, workspace := alphaWorkspaceSnapshot(nil)
	closedAt := time.Date(2026, 10, 15, 9, 30, 0, 0, time.Local)
	snapshot.Roots[0].Directories[0].Closed = []model.ClosedSession{
		{ID: "closed-2", Name: "2", Agent: model.AgentClaude, ClosedAt: closedAt},
		{ID: "closed-1", Name: "1", ClosedAt: closedAt.Add(-time.Hour)},
	}
	backend := &fakeBackend{
		snapshot: snapshot, workspace: workspace,
		createdTab: model.Tab{ID: "tab-1", WorkspaceID: workspace.ID, Name: "2", Running: true},
	}
	value := newDashboard(backend, snapshot)
	value.width, value.height = 120, 30

	if command := send(&value, tea.MouseClickMsg{X: 4, Y: 3, Button: tea.MouseLeft}); command != nil {
		t.Fatalf("clicking an idle workspace ran %T before a choice", command())
	}
	if value.modal != workspaceActionsModal || !value.palette.sessionChoice || value.navIndex != 1 {
		t.Fatalf("click = (modal %v, session choice %v, index %d)", value.modal, value.palette.sessionChoice, value.navIndex)
	}
	view := value.dimensions()
	popup, left, top := value.workspaceActionPopup(value.width, view.bodyHeight)
	originX, originY := view.terminalOrigin()
	panelWidth := ansi.StringWidth(popup[0])
	if left-originX != (view.rightWidth-panelWidth)/2 || top-originY != (view.bodyHeight-originY-len(popup))/2 {
		t.Fatalf("session choice at (%d, %d), want the middle of the terminal pane", left, top)
	}
	rendered := ansi.Strip(strings.Join(popup, "\n"))
	if !strings.Contains(rendered, "Open a session in alpha") {
		t.Fatalf("session choice has no title:\n%s", rendered)
	}
	newSession := strings.Index(rendered, "New session")
	newest := strings.Index(rendered, "2 · Claude Code · 10-15 09:30")
	older := strings.Index(rendered, "1 · 10-15 08:30")
	if newSession < 0 || newest < newSession || older < newest || strings.Contains(rendered, "Delete workspace") {
		t.Fatalf("session choice:\n%s", rendered)
	}

	// The title takes the first row and the REOPEN heading follows New
	// session, so the newest closed session is three rows down.
	command := send(&value, tea.MouseClickMsg{X: left + 2, Y: top + 3, Button: tea.MouseLeft})
	if command == nil || value.modal != noModal {
		t.Fatalf("reopen = (command %v, modal %v)", command, value.modal)
	}
	command = send(&value, commandMessage[workspaceMsg](t, command))
	send(&value, commandMessage[tabMsg](t, command))
	if backend.reopenedID != "closed-2" || backend.createCount != 1 {
		t.Fatalf("reopened = %q after %d creates, want closed-2 once", backend.reopenedID, backend.createCount)
	}
}

func TestClosedSessionLabelNamesTheAgentAndTheAge(t *testing.T) {
	now := time.Date(2026, 10, 16, 14, 0, 0, 0, time.Local)
	for _, probe := range []struct {
		closed model.ClosedSession
		want   string
	}{
		{model.ClosedSession{Name: "1", Agent: model.AgentCodex, ClosedAt: now.Add(-20 * time.Second)}, "1 · Codex · just now"},
		{model.ClosedSession{Name: "1", Agent: model.AgentClaude, ClosedAt: now.Add(-5 * time.Minute)}, "1 · Claude Code · 5m ago"},
		{model.ClosedSession{Name: "2", ClosedAt: now.Add(-3 * time.Hour)}, "2 · 3h ago"},
		{model.ClosedSession{Name: "3", ClosedAt: now.AddDate(0, 0, -1).Add(-time.Minute)}, "3 · 10-15 13:59"},
	} {
		if got := closedSessionLabel(probe.closed, now); got != probe.want {
			t.Fatalf("label = %q, want %q", got, probe.want)
		}
	}
}
