// Laying the screen out and drawing it: the pane split, the workspace tree, the
// tab rail, the status row, and the pieces of text they are all built from.

package ui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/rivo/uniseg"

	"github.com/opspresso/romty/internal/display"
	"github.com/opspresso/romty/internal/gitrepo"
	"github.com/opspresso/romty/internal/model"
)

func openTabMarkers(styles *uiStyles, base lipgloss.Style, tabs []model.Tab, animationFrame int) string {
	var result strings.Builder
	for _, tab := range tabs {
		result.WriteString(openTabMarker(styles, base, tab, animationFrame))
	}
	return result.String()
}

// openTabMarker is one running tab's agent and phase in a single cell, the
// same mark the workspace tree and the tab bar both show. A tab that is not
// running has none.
func openTabMarker(styles *uiStyles, base lipgloss.Style, tab model.Tab, animationFrame int) string {
	if !tab.Running {
		return ""
	}
	style := base.Foreground(styles.agentPlain.GetForeground())
	switch tab.Agent {
	case model.AgentClaude:
		style = style.Foreground(styles.agentClaude.GetForeground())
	case model.AgentCodex:
		style = style.Foreground(styles.agentCodex.GetForeground())
	case model.AgentOpenCode:
		style = style.Foreground(styles.agentOpenCode.GetForeground())
	case model.AgentKiro:
		style = style.Foreground(styles.agentKiro.GetForeground())
	case model.AgentNode:
		style = style.Foreground(styles.agentNode.GetForeground())
	}
	marker := "●"
	switch phase := tab.AgentPhase; {
	case phase.Busy():
		marker = agentAnimationFrames[animationFrame%len(agentAnimationFrames)]
	case phase == model.AgentPhaseIdle || phase == model.AgentPhaseStopped:
		marker = "○"
	case phase == model.AgentPhaseCompleted:
		marker = "✓"
	case phase == model.AgentPhaseInterrupted:
		marker = "□"
	case phase == model.AgentPhaseWaitingInput:
		marker = "▲"
	case phase == model.AgentPhaseWaitingApproval:
		marker = "■"
	case phase == model.AgentPhaseError:
		marker = "★"
	}
	if phase := tab.AgentPhase; phase.Waiting() || phase == model.AgentPhaseError {
		// An agent that needs the user is drawn in reverse: the shape alone
		// is the same weight as a busy agent's, and this is the state the
		// tree exists to make visible.
		style = style.Reverse(true).Bold(true)
	}
	return style.Render(marker)
}

// layout is the one description of where things sit on screen. Its fields
// are named so a call site cannot swap two widths unnoticed.
type layout struct {
	leftWidth int
	// separator is what sits between the panes, which is zero while the
	// workspace pane is hidden. The origin and the mouse translation read it
	// rather than separatorWidth, because a hidden pane draws no divider.
	separator      int
	rightWidth     int
	bodyHeight     int
	terminalHeight int
}

// onDivider reports a pointer on the divider between the panes.
func (l layout) onDivider(mouse tea.Mouse) bool {
	return l.separator > 0 && mouse.Y < l.bodyHeight &&
		mouse.X >= l.leftWidth && mouse.X < l.leftWidth+l.separator
}

// inNavigation reports a pointer over the workspace pane.
func (l layout) inNavigation(mouse tea.Mouse) bool {
	return mouse.X < l.leftWidth && mouse.Y < l.bodyHeight
}

// tabBarX is the pointer's column inside the tab bar, the terminal pane's
// first row, and whether the pointer is on that bar.
func (l layout) tabBarX(mouse tea.Mouse) (int, bool) {
	origin := l.leftWidth + l.separator
	if mouse.Y != 0 || mouse.X < origin {
		return 0, false
	}
	return mouse.X - origin, true
}

// screenWidth uses the host's actual columns, including phone screens below
// 40 columns. The fallback only applies before the first window size arrives.
func (m dashboard) screenWidth() int {
	if m.width <= 0 {
		return 40
	}
	return m.width
}

// bodySize is the screen the modals and the pointer handlers work in: that
// width, and the height left once the shortcut rail and the status bar have
// taken their rows.
func (m dashboard) bodySize() (int, int) {
	return m.screenWidth(), m.dimensions().bodyHeight
}

// terminalOrigin is where the terminal's own first cell lands on screen, which
// the cursor and mouse translation both need. Deriving it here keeps it tied
// to the separator and tab bar rather than repeated as a literal.
func (l layout) terminalOrigin() (int, int) {
	return l.leftWidth + l.separator, terminalTop
}

// paneWidth is the workspace pane's width as configured, whether or not the
// narrow layout is currently showing it. Config reads and adjusts this one,
// because a hidden pane still has a width to come back to.
func (m dashboard) paneWidth() int {
	width := m.screenWidth()
	leftWidth := m.config.LeftWidth
	if leftWidth == 0 {
		leftWidth = min(max(width/4, minimumLeftWidth), 28)
	}
	return max(min(leftWidth, width-20), 0)
}

// navigationHidden reports whether the terminal has the whole screen. The
// workspace tree is not what the keyboard is in, and on a narrow screen it is
// half of what the terminal could be, so focus takes it away and Ctrl+/ or F7
// brings it back.
func (m dashboard) navigationHidden() bool {
	if m.screenWidth() >= narrowLayoutWidth {
		return false
	}
	return m.focus == terminalPane && m.terminal != nil
}

// fileViewLayout is the file view's own split. The file view has two panes of
// its own, so the narrow layout does not apply to it, and it is kept out of
// dimensions rather than folded into it: the terminal is not on screen while
// the view is open, and sizing the PTY to a split it never appears in made a
// full-screen guest reflow on the way in and again on the way out.
func (m dashboard) fileViewLayout() layout {
	width := m.screenWidth()
	view := m.dimensions()
	view.leftWidth = m.paneWidth()
	view.separator = min(separatorWidth, width-1)
	view.rightWidth = width - view.leftWidth - view.separator
	return view
}

func (m dashboard) dimensions() layout {
	width := m.screenWidth()
	height := max(m.height, 10)
	leftWidth, separator := m.paneWidth(), min(separatorWidth, width-1)
	if m.navigationHidden() {
		leftWidth, separator = 0, 0
	}
	bodyHeight := height - 2
	return layout{
		leftWidth:      leftWidth,
		separator:      separator,
		rightWidth:     width - leftWidth - separator,
		bodyHeight:     bodyHeight,
		terminalHeight: max(bodyHeight-terminalTop, 1),
	}
}

func (m dashboard) terminalSize() (uint16, uint16) {
	view := m.dimensions()
	return uint16(min(view.rightWidth, 65535)), uint16(min(view.terminalHeight, 65535))
}

// windowTitle names romty and the machine so terminal tabs on different hosts
// stay distinguishable.
//
// The count of agents waiting for the user follows, so a terminal tab that is
// not in front still says that something needs an answer.
func (m dashboard) windowTitle() string {
	title := "romty"
	if m.hostname != "" {
		title += " · " + display.Text(m.hostname)
	}
	if summary := m.attention().summary(); summary != "" {
		title += " · " + summary
	}
	return title
}

func (m dashboard) View() tea.View {
	content := m.render()
	view := tea.NewView(content)
	view.AltScreen = true
	view.WindowTitle = m.windowTitle()
	view.MouseMode = m.mouseMode()
	view.KeyboardEnhancements.ReportAlternateKeys = true
	view.ReportFocus = true
	if !m.fileView.active && !m.scrollback && m.focus == terminalPane && m.terminal != nil {
		if cursor := m.terminal.cursor(); cursor != nil {
			originX, originY := m.dimensions().terminalOrigin()
			cursor.X, cursor.Y = cursor.X+originX, cursor.Y+originY
			view.Cursor = cursor
		}
	}
	return view
}

func (m dashboard) render() string {
	view := m.dimensions()
	width := m.screenWidth()
	// Scrollback replaces the split rather than drawing over it, so the panes
	// it hides are not built at all.
	var lines []string
	switch {
	case m.fileView.active:
		diff := m.fileViewLayout()
		lines = m.renderFileViewPanes(diff.leftWidth, diff.rightWidth, diff.bodyHeight)
	case m.scrollback || m.navigationHidden():
		// The narrow layout lays out the way scrollback does, because a pane
		// that is hidden is not a pane to leave empty beside a divider.
		lines = m.renderRows(m.renderTerminal(width), width, view.bodyHeight)
	default:
		lines = m.renderPanes(view.leftWidth, view.rightWidth, view.bodyHeight)
	}
	if m.modal == workspaceActionsModal {
		// The action palette is anchored on the row it belongs to and is meant
		// to read as part of the tree, so what is around it stays as it was.
		// The session choice is drawn the same way, in the terminal pane.
		lines = m.overlayWorkspaceActions(lines, width, view.bodyHeight)
	} else if m.modal != noModal {
		lines = m.overlayModal(dimBackdrop(m.styles, lines), width, view.bodyHeight)
	}
	lines = append(lines, m.renderStatus(width, view.bodyHeight)...)
	for index, line := range lines {
		lines[index] = truncate(line, width)
	}
	return strings.Join(lines, "\n")
}

func (m dashboard) renderPanes(leftWidth, rightWidth, bodyHeight int) []string {
	headSeparator, bodySeparator := m.paneSeparators()
	separator := m.dimensions().separator
	return mergePanes(
		m.renderNavigation(leftWidth, bodyHeight), m.renderTerminal(rightWidth),
		leftWidth, rightWidth, bodyHeight,
		func(row int) string {
			if row == 0 {
				return truncate(headSeparator, separator)
			}
			return truncate(bodySeparator, separator)
		})
}

// mergePanes lays two panes side by side for the height of the body, padding
// each row of the left one out to its width so the divider stands in a column.
// The workspace split and the file view both do this; the only difference is
// that the split carries the focus arrow on its first row, which is why the
// separator is asked for per row rather than given once.
func mergePanes(left, right []string, leftWidth, rightWidth, height int, separator func(row int) string) []string {
	lines := make([]string, 0, height)
	for row := range height {
		leftLine, rightLine := "", ""
		if row < len(left) {
			leftLine = left[row]
		}
		if row < len(right) {
			rightLine = right[row]
		}
		lines = append(lines,
			pad(truncate(leftLine, leftWidth), leftWidth)+separator(row)+truncate(rightLine, rightWidth))
	}
	return lines
}

// paneHeaderChips is paneHeader with rendered chips at the right end of the
// rule, in order. The title gives way first, so the chips stay readable on a
// narrow pane; when the chips alone do not fit, the leading ones go, so the
// last chip is the one that matters most.
func (m dashboard) paneHeaderChips(style lipgloss.Style, title string, width int, chips ...string) string {
	if len(chips) == 0 {
		return m.paneHeader(style, title, width)
	}
	rendered := strings.Join(chips, " ")
	for len(chips) > 1 && lipgloss.Width(rendered)+1 >= width {
		chips = chips[1:]
		rendered = strings.Join(chips, " ")
	}
	room := width - lipgloss.Width(rendered) - 1
	if room < 1 {
		return truncate(rendered, width)
	}
	return m.paneHeader(style, title, room) + " " + rendered
}

// paneHeader is a pane's title chip and the rule that runs from it to the
// pane's edge. Three panes drew it, and the rule's width is a subtraction each
// of them had to get right against a title that may have been truncated.
func (m dashboard) paneHeader(style lipgloss.Style, title string, width int) string {
	rendered := style.Render(truncate(title, width))
	return rendered + m.styles.tabRail.Render(
		strings.Repeat("─", max(width-lipgloss.Width(rendered), 0)))
}

// renderRows lays out a single full-width pane. Copy mode uses it so every row
// holds terminal output alone and a plain drag in the host terminal selects
// exactly what is on screen, with no workspace tree spliced into each line.
func (m dashboard) renderRows(rows []string, width, height int) []string {
	lines := make([]string, 0, height+2)
	for row := range height {
		line := ""
		if row < len(rows) {
			line = rows[row]
		}
		lines = append(lines, truncate(line, width))
	}
	return lines
}

// renderStatus returns the shortcut rail and the status bar. Only the default
// branch keeps a contextual rail; every other state uses a plain full-width one.
func (m dashboard) renderStatus(width, bodyHeight int) []string {
	rail := m.styles.tabRail.Render(strings.Repeat("─", width))
	var status string
	switch {
	case m.daemonRestarting:
		status = m.renderActivityStatus("STARTING", "romty daemon", width)
	case m.daemonDown && (m.errorFrom == daemonError || m.errorMessage == ""):
		// The way back while the daemon is gone. Another failure reported
		// meanwhile takes the status bar below, and the rail keeps naming
		// the daemon, so neither hides the other.
		message := daemonStoppedMessage
		if m.errorFrom == daemonError && m.errorMessage != "" {
			message = m.errorMessage
		}
		status = truncate(m.styles.errorLabel.Render(" DAEMON ")+" "+m.styles.errorText.Render(display.Text(message)), width)
	case m.errorMessage != "":
		if m.daemonDown {
			rail = renderShortcutRailNote(m.styles, width, m.railNote())
		}
		label, text, title := m.styles.errorLabel, m.styles.errorText, " ERROR "
		if m.noticeMessage {
			label, text, title = m.styles.noticeLabel, m.styles.noticeText, " NOTE "
		}
		status = truncate(label.Render(title)+" "+text.Render(display.Text(m.errorMessage)), width)
	case m.tabPending || m.restorePending:
		status = m.renderActivityStatus("OPENING", "preparing terminal", width)
	case m.tabClosePending != "":
		status = m.renderActivityStatus("CLOSING", "terminating terminal", width)
	case m.modal == helpModal && m.helpTyping:
		status = truncate(
			m.styles.promptLabel.Render(" FIND ")+" "+
				m.styles.promptText.Render(display.Text(m.helpQuery))+
				m.styles.dividerActive.Render("█"),
			width,
		)
	case m.modal == helpModal:
		shortcuts := []shortcut{{key: "/", description: "search"}, {key: "Esc", description: "close"}}
		if m.helpQuery != "" {
			shortcuts = []shortcut{{key: "/", description: "search"}, {key: "Esc", description: "clear search"}}
		}
		if m.maximumHelpOffset(bodyHeight) > 0 {
			shortcuts = append([]shortcut{{key: "↑/↓/Wheel", description: "scroll"}}, shortcuts...)
		}
		status = renderShortcuts(m.styles, width, shortcuts...)
	case m.modal == aboutModal:
		status = renderShortcuts(m.styles, width, shortcut{key: "Esc", description: "close"})
	case m.modal == configModal:
		// The letter keys are drawn beside every row they belong to, so the
		// rail names the moves that are the same in every list instead of
		// listing four keycaps the modal is already showing.
		status = renderShortcuts(m.styles, width,
			shortcut{key: "↑/↓", description: "select"},
			shortcut{key: "Enter", description: "toggle"},
			shortcut{key: "←/→", description: "pane width"},
			shortcut{key: "Esc", description: "close"},
		)
	case m.modal == workspaceActionsModal:
		status = renderShortcuts(m.styles, width,
			shortcut{key: "↑/↓", description: "select"},
			shortcut{key: "Enter", description: "run"},
			shortcut{key: "Esc", description: "cancel"},
		)
	case m.modal == noModal && m.pullRun.pending:
		activity := m.pullRun.action.String() + " in " + display.Text(m.pullRun.target.Name)
		if m.pullRun.progress != "" {
			activity += " · " + display.Text(m.pullRun.progress)
		}
		status = m.renderActivityStatus("RUNNING", activity, width)
	case m.modal == gitActionsModal && m.gitRun.pending:
		activity := m.gitRun.action.String() + " in " + display.Text(m.gitRun.target.Name)
		status = m.renderActivityStatus("RUNNING", activity, width)
	case m.modal == gitActionsModal && m.gitRun.complete:
		shortcuts := []shortcut{
			{key: "Enter", description: "actions"},
			{key: "Esc", description: "close"},
		}
		if m.gitRun.action != gitrepo.ActionPullChildren {
			shortcuts = append([]shortcut{{key: "t", description: "terminal"}, {key: "f", description: "file changes"}}, shortcuts...)
		}
		if m.maximumGitActionOffset(bodyHeight) > 0 {
			shortcuts = append([]shortcut{{key: "↑/↓", description: "scroll"}}, shortcuts...)
		}
		status = renderShortcuts(m.styles, width, shortcuts...)
	case m.modal == gitActionsModal:
		status = renderShortcuts(m.styles, width,
			shortcut{key: "↑/↓", description: "select"},
			shortcut{key: "Enter", description: "run"},
			shortcut{key: "s/u/p/P/b", description: "run by letter"},
			shortcut{key: "Esc", description: "cancel"},
		)
	case m.modal == branchModal && m.branches.confirming == nil:
		escape := shortcut{key: "Esc", description: "close"}
		if m.branches.query != "" {
			escape.description = "clear filter"
		}
		status = renderShortcuts(m.styles, width,
			shortcut{key: "type", description: "filter or name a new branch"},
			shortcut{key: "↑/↓", description: "select"},
			shortcut{key: "Enter", description: "switch"},
			escape,
		)
	case m.modal == shutdownModal && m.shutdownPending:
		// The request is already out; no key can take it back.
		status = m.renderActivityStatus("STOPPING", "waiting for the daemon to stop", width)
	case m.modal == browseModal && m.browse.loading:
		status = m.renderActivityStatus("READING", display.Text(m.browse.path), width)
	case m.modal == browseModal:
		status = renderShortcuts(m.styles, width,
			shortcut{key: "↑/↓", description: "select"},
			shortcut{key: "→", description: "open"},
			shortcut{key: "←", description: "up"},
			shortcut{key: "Enter", description: "add root"},
			shortcut{key: "/", description: "type a path"},
			shortcut{key: "Esc", description: "cancel"},
		)
	case m.modal == inputModal && m.input.pending:
		status = m.renderActivityStatus("SAVING", m.input.kind.pending(), width)
	case m.modal == hookInstallModal && m.hookInstallPending:
		status = m.renderActivityStatus("INSTALLING", "updating agent status hooks", width)
	case len(m.modalActions()) > 0:
		// A question modal draws its answers as buttons; the rail repeats
		// them so the keys are named where every other state names its own.
		actions := m.modalActions()
		shortcuts := make([]shortcut, len(actions))
		for index, action := range actions {
			shortcuts[index] = action.shortcut
		}
		status = renderShortcuts(m.styles, width, shortcuts...)
	case m.fileView.active:
		rail = renderShortcutRail(m.styles, width,
			shortcut{key: "Ctrl+Shift+F", description: "close file view"},
		)
		shortcuts := []shortcut{{key: "↑/↓", description: "item"}}
		shortcuts = append(shortcuts, shortcut{key: "←/→/Enter", description: "folder"})
		if m.fileView.mode == changedFilesView {
			shortcuts = append(shortcuts, shortcut{key: "F6", description: "layout"})
		}
		shortcuts = append(shortcuts,
			shortcut{key: "Ctrl+↑/↓", description: "line"},
			shortcut{key: "PgUp/PgDn", description: "page"},
			shortcut{key: "Home/End", description: "first/last"},
			shortcut{key: "F5", description: "refresh"},
			shortcut{key: "Esc", description: "close"},
		)
		status = renderShortcuts(m.styles, width, shortcuts...)
	case m.treeFiltering && m.focus == leftPane:
		status = truncate(
			m.styles.promptLabel.Render(" FIND ")+" "+
				m.styles.promptText.Render(display.Text(m.treeQuery))+
				m.styles.dividerActive.Render("█")+"  "+
				renderShortcuts(m.styles, width, shortcut{key: "↑/↓", description: "select"},
					shortcut{key: "Enter", description: "open"}, shortcut{key: "Esc", description: "clear"}),
			width,
		)
	case m.scrollback && m.search.typing:
		status = truncate(
			m.styles.promptLabel.Render(" FIND ")+" "+
				m.styles.promptText.Render(display.Text(m.search.query))+
				m.styles.dividerActive.Render("█"),
			width,
		)
	case m.scrollback:
		shortcuts := []shortcut{
			{key: "↑/↓", description: "line"},
			{key: "PgUp/PgDn", description: "page"},
			{key: "/", description: "find"},
		}
		position := m.scrollbackPosition()
		if len(m.search.matches) > 0 {
			shortcuts = append(shortcuts, shortcut{key: "n/N", description: "match"})
			position += fmt.Sprintf("  %s %d/%d", display.Text(m.search.query),
				len(m.search.matches)-m.search.index, len(m.search.matches))
		}
		// Esc leaves in every terminal; the chord does not reach romty in a
		// terminal without the Kitty keyboard protocol.
		shortcuts = append(shortcuts, shortcut{key: "Esc", description: "exit"})
		status = truncate(
			m.styles.promptLabel.Render(" SCROLLBACK ")+" "+
				m.styles.shortcutDescription.Render(position)+"  "+
				renderShortcuts(m.styles, width, shortcuts...),
			width,
		)
	default:
		contextShortcuts := []shortcut{
			{key: "Enter", description: "open"},
			{key: "↑/↓", description: "workspace"},
			{key: "←/→", description: "tabs"},
			{key: "Space", description: "fold"},
			{key: "Tab", description: "terminal"},
		}
		if m.focus == terminalPane {
			// F7 is in the status row below; the rail names the chord the
			// row has no room for.
			contextShortcuts = []shortcut{{key: "Ctrl+/", description: "tree"}}
		}
		waiting := m.attention()
		if waiting.input+waiting.approval > 0 {
			// The way to the agent that is waiting comes first while one is,
			// and only then: a shortcut for nothing would be noise.
			jump := shortcut{key: "a", description: "waiting agent"}
			if m.focus == terminalPane {
				jump.key = "Ctrl+/ a"
			}
			contextShortcuts = append([]shortcut{jump}, contextShortcuts...)
		}
		if summary := waiting.summary(); summary != "" && m.navigationHidden() {
			// The narrow layout hides the tree and its badge, so the count
			// leads the rail. It is a rail entry rather than the note, which
			// gives way first on a phone-width screen.
			contextShortcuts = append([]shortcut{{key: summary, description: "need you"}}, contextShortcuts...)
		}
		if len(m.state.Roots) == 0 && m.terminal == nil {
			// Before the first root nothing but adding one does anything.
			contextShortcuts = []shortcut{{key: "F2", description: "add a root directory"}}
		}
		rail = renderShortcutRailNote(m.styles, width, m.railNote(), contextShortcuts...)
		status = renderShortcuts(m.styles, width,
			shortcut{key: "F1", description: "help"},
			shortcut{key: "F2", description: "add root"},
			shortcut{key: "F3", description: "config"},
			shortcut{key: "F4", description: "quit"},
			shortcut{key: "F5", description: m.refreshLabel()},
			shortcut{key: "F6", description: "scrollback"},
			shortcut{key: "F7", description: "focus"},
		)
	}
	return []string{rail, status}
}

func (m dashboard) renderActivityStatus(title, description string, width int) string {
	frame := agentAnimationFrames[m.agentAnimationFrame%len(agentAnimationFrames)]
	label := m.styles.promptLabel.Render(" " + frame + " " + title + " ")
	return truncate(label+" "+m.styles.shortcutDescription.Render(description), width)
}

// paneSeparators returns the divider for the first body row, which carries the
// focus arrow, and the one shared by every remaining row.
func (m dashboard) paneSeparators() (string, string) {
	dividerStyle := m.styles.divider
	if m.navigationResize || m.hover.kind == hoverDivider {
		dividerStyle = m.styles.dividerActive
	}
	divider := dividerStyle.Render("│")
	if m.focus == leftPane {
		return m.styles.dividerActive.Render("◀") + divider + " ", " " + divider + " "
	}
	return " " + divider + m.styles.dividerActive.Render("▶"), " " + divider + " "
}

// renderNavigation windows the tree around the cursor so the selected item stays
// visible when the item count exceeds the pane height.
func (m dashboard) renderNavigation(width, height int) []string {
	titleStyle := m.styles.paneTitle
	if m.focus == leftPane {
		titleStyle = m.styles.paneTitleActive
	}
	title := " romty "
	if m.newerRelease != "" {
		// An arrow says "newer version" where an asterisk said nothing a
		// user could guess; About names the version.
		title = " romty ↑ "
	}
	if m.hostname != "" {
		title += "· " + display.Text(m.hostname) + " "
	}
	var chips []string
	if m.keepingAwake() {
		// Coloured on its own: in the muted title colour it was too faint to see.
		chips = append(chips, m.styles.awake.Render("☕"))
	}
	if summary := m.attention().summary(); summary != "" {
		chips = append(chips, m.styles.attention.Render(" "+summary+" "))
	}
	lines := []string{m.paneHeaderChips(titleStyle, title, width, chips...), ""}
	items := m.navigationItems()
	// A collapsed root stands in for the open workspace it hides.
	hiddenCurrent := ""
	if m.selectedPath != "" && workspaceIndex(items, m.selectedPath) < 0 {
		if item, ok := m.workspaceItem(m.selectedPath); ok {
			hiddenCurrent = item.root.Path
		}
	}
	available := max(height-len(lines), 0)
	start, end := navigationWindow(items, m.navOffset, available)
	for index := start; index < end; index++ {
		item := items[index]
		current := item.workspace.Path == m.selectedPath || item.isRoot && item.workspace.Path == hiddenCurrent
		itemLines := m.renderNavigationItem(item, index, current, width)
		remaining := max(height-len(lines), 0)
		lines = append(lines, itemLines[:min(len(itemLines), remaining)]...)
	}
	if len(items) == 0 && m.treeQuery != "" {
		lines = append(lines, m.styles.empty.Render("  No workspace matches"))
	} else if len(items) == 0 {
		lines = append(lines,
			m.styles.empty.Render("  No roots"),
			m.styles.empty.Render("  Press F2 to add one"),
		)
	}
	return lines
}

func navigationWindow(items []navItem, offset, available int) (int, int) {
	if len(items) == 0 || available <= 0 {
		return 0, 0
	}
	lastStart := len(items) - 1
	used := navigationRows(items[lastStart])
	for lastStart > 0 && used+navigationRows(items[lastStart-1]) <= available {
		lastStart--
		used += navigationRows(items[lastStart])
	}
	start := min(max(offset, 0), lastStart)
	end := start
	used = 0
	for end < len(items) && used+navigationRows(items[end]) <= available {
		used += navigationRows(items[end])
		end++
	}
	if end == start {
		end++
	}
	return start, end
}

// navigationRows is the height of an item in the tree. A root takes one row,
// plus the blank row that sets it apart from the item above. A workspace takes
// one row, plus one for its Git state when it is a repository.
func navigationRows(item navItem) int {
	if item.isRoot && item.separator || !item.isRoot && item.hasGit {
		return 2
	}
	return 1
}

func (m dashboard) renderNavigationItem(item navItem, index int, isCurrent bool, width int) []string {
	isSelected := m.focus == leftPane && index == m.navIndex
	indicator := " "
	if isCurrent {
		indicator = "▎"
	}
	if isSelected {
		indicator = "▌"
	}
	branch := "-"
	name := indicator + " " + branch + " " + display.Text(item.workspace.Name)
	style := m.styles.navigationItem
	if item.isRoot {
		arrow := "▾ "
		if item.collapsed {
			arrow = "▸ "
		}
		name = indicator + arrow + display.Text(item.root.Name)
		style = m.styles.navigationRoot
		if item.failure != "" {
			name = indicator + "✗ " + display.Text(item.root.Name)
			style = m.styles.errorText
		}
	}
	if isCurrent {
		style = m.styles.navigationCurrent
	}
	if isSelected {
		style = m.styles.navigationSelected
	} else if m.hover.kind == hoverNavigation && m.hover.index == index {
		style = m.styles.hovered(style)
	}
	markers := openTabMarkers(m.styles, style, item.tabs, m.agentAnimationFrame) +
		openTabMarkers(m.styles, style, item.hiddenTabs, m.agentAnimationFrame)
	if m.rowHasUnseenBell(item) {
		// A bell nobody has heard yet, in the attention colour.
		markers += m.styles.attention.Render("!")
	}
	var nameLine string
	if markers != "" {
		available := width - lipgloss.Width(markers) - 2
		if available > 0 {
			name = truncate(name, available)
			name += strings.Repeat(" ", max(width-lipgloss.Width(name)-lipgloss.Width(markers), 2))
			nameLine = style.Render(name) + markers
		}
	}
	if nameLine == "" {
		nameLine = style.Render(pad(truncate(name, width), width))
	}
	if item.isRoot {
		if item.separator {
			return []string{"", nameLine}
		}
		return []string{nameLine}
	}
	if !item.hasGit {
		return []string{nameLine}
	}
	return []string{nameLine, m.renderNavigationGit(item, indicator, style, width)}
}

func (m dashboard) renderTerminal(width int) []string {
	tabs := m.visibleTabs()
	hover := -1
	closeHover := -1
	if m.hover.kind == hoverTab {
		hover = m.hover.index
	} else if m.hover.kind == hoverTabClose {
		closeHover = m.hover.index
	}
	lines := renderTabBarWithHover(m.styles, tabs, m.tabIndex, hover, closeHover, m.agentAnimationFrame, width)
	if m.modal == workspaceActionsModal && m.palette.sessionChoice {
		// The session choice is drawn over this pane, which it replaces.
		return lines
	}
	if m.terminal != nil {
		if label := m.tabPreviewLabel(); label != "" && len(lines) > 1 {
			// The tab row shows the cursor's workspace while the terminal
			// below stays the open one; the label says whose tabs they are.
			labelled := m.styles.empty.Render(" " + label + " ")
			lines[1] = truncate(lines[1], max(width-lipgloss.Width(labelled), 0)) + labelled
		}
		return append(lines, m.terminal.renderViewport(m.scrollOffset)...)
	}
	if m.daemonDown {
		return append(lines,
			"",
			m.styles.modalStrong.Render("  The romty daemon stopped"),
			"",
			m.styles.modalBody.Render("  Its terminals have ended. A romty stop saved them, and Enter"),
			m.styles.modalBody.Render("  on a workspace offers to reopen them once the daemon runs."),
			"",
			"  "+m.styles.shortcutKey.Render(" F5 ")+" "+m.styles.modalBody.Render("start the daemon again"),
		)
	}
	if len(m.state.Roots) == 0 {
		return append(lines,
			"",
			m.styles.modalStrong.Render("  Add a directory to start"),
			"",
			"  "+m.styles.shortcutKey.Render(" F2 ")+" "+m.styles.modalBody.Render("pick a directory, such as ~/projects"),
			"",
			m.styles.empty.Render("  romty lists it as a root and each directory in it as a workspace."),
			m.styles.empty.Render("  Each workspace keeps its own terminals, even after romty closes."),
		)
	}
	if _, ok := m.navigationItem(); m.focus == leftPane && !ok {
		return append(lines, m.styles.empty.Render("  Select a root or workspace"))
	}
	if len(tabs) == 0 {
		// Say what Enter does here: start a terminal, or ask which session to
		// open when there are closed ones to reopen.
		hint := "  Press Enter to open a terminal here"
		if item, ok := m.navigationItem(); ok && m.needsSessionChoice(item) {
			hint = "  Press Enter to open or reopen a session"
		}
		return append(lines, m.styles.empty.Render(hint))
	}
	if m.tabIndex < len(tabs) {
		return append(lines, m.styles.empty.Render("  Press Enter to open "+display.Text(tabs[m.tabIndex].Name)))
	}
	return append(lines, m.styles.empty.Render("  Press Enter to open a new tab"))
}

// refreshLabel is what F5 does now: start a daemon that stopped, or refresh.
func (m dashboard) refreshLabel() string {
	if m.daemonDown && m.restartDaemon != nil {
		return "restart daemon"
	}
	return "refresh"
}

// tabPreviewLabel names the workspace whose tabs the tab row shows when that
// is not the workspace of the open terminal, which happens while the cursor in
// the tree is on another workspace. It is empty otherwise.
func (m dashboard) tabPreviewLabel() string {
	if m.focus != leftPane || m.scrollback {
		return ""
	}
	item, ok := m.navigationItem()
	if !ok || item.workspace.Path == m.selectedPath {
		return ""
	}
	return "tabs of " + display.Text(item.workspace.Name) + " · Enter opens"
}

// newTabLabel is the slot after the last tab that opens a new one.
const newTabLabel = "  +  "

// tabLabel is a tab's text in the tab bar. A running tab leaves one cell
// after the leading gap for its status marker, which is drawn in its own
// color, so the text here only reserves the width the hit test also measures.
//
// The name is used as given. fitTabNames turns a tab's stored name into the
// name shown, once; every path that draws or measures a tab row goes through
// it, so a shortened name is never widened again here.
func tabLabel(tab model.Tab) (prefix, rest string) {
	name := display.Text(tab.Name)
	if tab.Running {
		return "  ", " " + name + "  × "
	}
	return "", "  " + name + "  × "
}

// tabDisplayName is the name the tab row shows. A tab still called by the
// number romty gave it also names the program detected in it, such as
// "1 claude", so tabs are told apart without renaming each one. A name the
// user chose is shown as it is.
func tabDisplayName(tab model.Tab) string {
	name := display.Text(tab.Name)
	program := agentCommandNames[tab.Agent]
	if program == "" || !isDefaultTabName(tab.Name) {
		return name
	}
	return name + " " + program
}

// isDefaultTabName reports a name made of digits alone, which is the shape of
// the names the daemon gives new tabs.
func isDefaultTabName(name string) bool {
	return name != "" && strings.Trim(name, "0123456789") == ""
}

// agentCommandNames are the commands that start each detected program, the
// way a user types them.
var agentCommandNames = map[model.Agent]string{
	model.AgentClaude:   "claude",
	model.AgentCodex:    "codex",
	model.AgentOpenCode: "opencode",
	model.AgentKiro:     "kiro",
	model.AgentNode:     "node",
}

func tabLabelWidth(tab model.Tab) int {
	prefix, rest := tabLabel(tab)
	width := lipgloss.Width(prefix) + lipgloss.Width(rest)
	if tab.Running {
		width++
	}
	return width
}

// fitTabNames shortens tab names until every tab and the + slot fit in width,
// so a crowded row still shows each tab and the way to open another one. The
// other tabs give way before the active one, whose name says what is on
// screen. The names are for drawing and hit-testing only; the tabs themselves
// keep their names. When even one-character names do not fit, the row is cut
// at its end.
func fitTabNames(tabs []model.Tab, active, width int) []model.Tab {
	rowWidth := func(tabs []model.Tab) int {
		total := lipgloss.Width(newTabLabel)
		for _, tab := range tabs {
			total += tabLabelWidth(tab) + 1
		}
		return total
	}
	// Fit the names as shown, program and all.
	tabs = slices.Clone(tabs)
	for index := range tabs {
		tabs[index].Name = tabDisplayName(tabs[index])
	}
	if rowWidth(tabs) <= width {
		return tabs
	}
	longest := 0
	for _, tab := range tabs {
		longest = max(longest, lipgloss.Width(tab.Name))
	}
	fitted := slices.Clone(tabs)
	shrink := func(includeActive bool) bool {
		for limit := longest - 1; limit >= 1; limit-- {
			for index, tab := range tabs {
				if index != active || includeActive {
					fitted[index].Name = shortenName(tab.Name, limit)
				}
			}
			if rowWidth(fitted) <= width {
				return true
			}
		}
		return false
	}
	if !shrink(false) {
		shrink(true)
	}
	return fitted
}

// shortenName cuts name to limit columns, ending in an ellipsis. At one column
// it keeps the first character, which tells tabs apart where "…" would not;
// the row width is measured on the result, so a wide one is counted as it is.
func shortenName(name string, limit int) string {
	if lipgloss.Width(name) <= limit {
		return name
	}
	if limit <= 1 {
		// The first grapheme whatever its width: a wide character such as
		// Korean is two columns, and cutting to one would leave nothing.
		first, _, _, _ := uniseg.FirstGraphemeClusterInString(name, -1)
		return first
	}
	return ansi.Truncate(name, limit, "…")
}

func renderTabBarWithHover(styles *uiStyles, tabs []model.Tab, active, hover, closeHover, animationFrame, width int) []string {
	tabs = fitTabNames(tabs, active, width)
	var tabsLine strings.Builder
	var railLine strings.Builder
	for index := 0; index <= len(tabs); index++ {
		if index > 0 {
			tabsLine.WriteString(" ")
			railLine.WriteString(styles.tabRail.Render("─"))
		}
		style := styles.tab
		railStyle := styles.tabRail
		railCharacter := "─"
		if index == active {
			style = styles.tabSelected
			railStyle = styles.tabRailSelected
			railCharacter = "━"
		} else if index == hover {
			style = styles.interactiveHover
			railStyle = styles.dividerActive
		}
		labelWidth := lipgloss.Width(newTabLabel)
		if index < len(tabs) {
			tab := tabs[index]
			prefix, rest := tabLabel(tab)
			if prefix != "" {
				tabsLine.WriteString(style.Render(prefix))
				tabsLine.WriteString(openTabMarker(styles, style, tab, animationFrame))
			}
			if index == closeHover {
				tabsLine.WriteString(style.Render(strings.TrimSuffix(rest, "× ")))
				tabsLine.WriteString(styles.interactiveHover.Render("× "))
			} else {
				tabsLine.WriteString(style.Render(rest))
			}
			labelWidth = tabLabelWidth(tab)
		} else {
			tabsLine.WriteString(style.Render(newTabLabel))
		}
		railLine.WriteString(railStyle.Render(strings.Repeat(railCharacter, labelWidth)))
	}
	remaining := width - lipgloss.Width(railLine.String())
	if remaining > 0 {
		railLine.WriteString(styles.tabRail.Render(strings.Repeat("─", remaining)))
	}
	return []string{truncate(tabsLine.String(), width), truncate(railLine.String(), width)}
}

// renderShortcuts draws the shortcuts that fit in width, in order, and drops
// the rest whole: a shortcut cut in the middle names neither its key nor what
// it does. Callers list the shortcuts most worth knowing first.
func renderShortcuts(styles *uiStyles, width int, values ...shortcut) string {
	var line strings.Builder
	used := 0
	for index, value := range values {
		segment := styles.shortcutKey.Render(" "+value.key+" ") + " " + styles.shortcutDescription.Render(value.description)
		gap := 0
		if index > 0 {
			gap = 2
		}
		segmentWidth := lipgloss.Width(segment)
		if used+gap+segmentWidth > width {
			if index == 0 {
				return truncate(segment, width)
			}
			break
		}
		if gap > 0 {
			line.WriteString("  ")
		}
		line.WriteString(segment)
		used += gap + segmentWidth
	}
	return line.String()
}

func renderShortcutRail(styles *uiStyles, width int, values ...shortcut) string {
	return renderShortcutRailNote(styles, width, "", values...)
}

// renderShortcutRailNote draws a note into the rule the rail is otherwise
// filled with, so a reading that is worth glancing at costs no row of its own.
// A note that does not fit is dropped rather than pushing the shortcuts off.
func renderShortcutRailNote(styles *uiStyles, width int, note string, values ...shortcut) string {
	shortcuts := renderShortcuts(styles, width, values...)
	fill := max(width-lipgloss.Width(shortcuts)-1, 0)
	if note != "" {
		rendered := styles.shortcutDescription.Render(note)
		if used := lipgloss.Width(rendered) + 3; used <= fill {
			return styles.tabRail.Render("─") + " " + rendered + " " +
				styles.tabRail.Render(strings.Repeat("─", fill-used)) + " " + shortcuts
		}
	}
	if fill == 0 {
		return shortcuts
	}
	return styles.tabRail.Render(strings.Repeat("─", fill)) + " " + shortcuts
}

func (m dashboard) renderNavigationGit(item navItem, indicator string, style lipgloss.Style, width int) string {
	prefix := indicator + "   "
	if !item.hasGit {
		return style.Render(pad(prefix, width))
	}

	branch := display.Text(item.git.Branch)
	if item.git.Detached {
		revision := item.git.Revision
		if len(revision) > 7 {
			revision = revision[:7]
		}
		branch = "@" + revision
	}
	marker := ""
	if item.git.Conflicted {
		marker = "!"
	} else if item.git.Dirty {
		marker = "*"
	}
	sync := ""
	if item.git.Ahead > 0 {
		sync += fmt.Sprintf(" ↑%d", item.git.Ahead)
	}
	if item.git.Behind > 0 {
		sync += fmt.Sprintf(" ↓%d", item.git.Behind)
	}

	available := max(width-lipgloss.Width(prefix)-lipgloss.Width(marker)-lipgloss.Width(sync)-2, 0)
	branch = truncate(branch, available)
	branchStyle := style.Foreground(m.styles.gitBranch.GetForeground())
	statusStyle := style.Foreground(m.styles.gitStatus.GetForeground())
	conflictStyle := style.Foreground(m.styles.gitConflict.GetForeground())
	line := style.Render(prefix) + branchStyle.Render("("+branch)
	if marker == "!" {
		line += conflictStyle.Render(marker)
	} else if marker != "" {
		line += statusStyle.Render(marker)
	}
	line += branchStyle.Render(")") + statusStyle.Render(sync)
	return line + style.Render(strings.Repeat(" ", max(width-lipgloss.Width(line), 0)))
}

func truncate(value string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(value) <= width {
		return value
	}
	return ansi.Truncate(value, width, "…")
}

func onOff(value bool) string {
	if value {
		return "on"
	}
	return "off"
}

func pad(value string, width int) string {
	missing := width - lipgloss.Width(value)
	if missing <= 0 {
		return value
	}
	return value + strings.Repeat(" ", missing)
}

// rowHasUnseenBell reports a bell unheard in one of the row's tabs, including
// those of the workspaces a collapsed root hides.
func (m dashboard) rowHasUnseenBell(item navItem) bool {
	for _, tabs := range [][]model.Tab{item.tabs, item.hiddenTabs} {
		for _, tab := range tabs {
			if tab.Running && m.unseenBell(tab) {
				return true
			}
		}
	}
	return false
}
