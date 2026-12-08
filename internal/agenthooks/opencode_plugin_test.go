package agenthooks

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/opspresso/romty/internal/testutil"
)

// pluginHarness drives the generated plugin through OpenCode 2's setup() and
// OpenCode 1's server() with fake contexts. Each report reaches a fake romty
// executable, which appends its input to a log.
const pluginHarness = `
import plugin from %q
const api = process.argv[2]
if (api === "2") {
  const hooks = {}
  let push
  const queue = []
  const ctx = {
    tool: { hook: async (name, fn) => { hooks[name] = fn } },
    event: { subscribe: () => ({ [Symbol.asyncIterator]: () => ({ next: () => queue.length ? Promise.resolve({ value: queue.shift(), done: false }) : new Promise((resolve) => { push = resolve }) }) }) },
  }
  const emit = (type, data) => push ? (push({ value: { type, data }, done: false }), push = undefined) : queue.push({ type, data })
  const cleanup = await plugin.setup(ctx)
  const tick = () => new Promise((resolve) => setTimeout(resolve, 20))
  emit("session.created", { sessionID: "ses-1" }); await tick()
  emit("session.created", { sessionID: "child", parentID: "ses-1" }); await tick()
  emit("session.execution.started", { sessionID: "ses-1" }); await tick()
  await hooks["execute.before"]({ sessionID: "ses-1", tool: "shell", id: "call-1" }); await tick()
  emit("permission.asked", { sessionID: "ses-1", tool: { callID: "call-1" } }); await tick()
  await hooks["execute.before"]({ sessionID: "child", tool: "read", id: "call-2" }); await tick()
  await hooks["execute.after"]({ sessionID: "ses-1", tool: "shell", id: "call-1", status: "error" }); await tick()
  emit("session.execution.interrupted", { sessionID: "ses-1" }); await tick()
  emit("session.execution.succeeded", { sessionID: "ses-1" }); await tick()
  cleanup()
} else {
  const hooks = await plugin.server()
  await hooks["chat.message"]({ sessionID: "ses-1" })
  await hooks["tool.execute.before"]({ sessionID: "ses-1", tool: "task", callID: "call-1" })
  await hooks.event({ event: { type: "permission.asked", properties: { sessionID: "ses-1", callID: "call-1" } } })
  await hooks.event({ event: { type: "session.created", properties: { info: { id: "child", parentID: "ses-1" } } } })
  await hooks["chat.message"]({ sessionID: "child" })
  await hooks["tool.execute.before"]({ sessionID: "child", tool: "read", callID: "call-2" })
  await hooks.event({ event: { type: "session.idle", properties: { sessionID: "child" } } })
  await hooks.event({ event: { type: "session.deleted", properties: { info: { id: "child", parentID: "ses-1" } } } })
  await hooks.event({ event: { type: "session.idle", properties: { sessionID: "ses-1" } } })
}
// Reporters receive their input over a pipe; stay alive until each one wrote.
const { readdirSync } = await import("node:fs")
for (let waited = 0; waited < 10000 && readdirSync(process.argv[3]).length < Number(process.argv[4]); waited += 20) {
  await new Promise((resolve) => setTimeout(resolve, 20))
}
`

func runPluginHarness(t *testing.T, api string, want int) []map[string]string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required to load the generated plugin")
	}
	directory := t.TempDir()
	reportsDirectory := filepath.Join(directory, "reports")
	if err := os.Mkdir(reportsDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	// Exercise JSON string escaping in the generated module and argv-based spawning.
	romty := filepath.Join(directory, "romty \"quoted\" \\ path")
	// One file per report, renamed into place once complete: detached
	// reporters run concurrently.
	script := "#!/bin/sh\ncat > '" + directory + "'/partial.$$ && mv '" + directory + "'/partial.$$ '" + reportsDirectory + "'/report.$$\n"
	if err := os.WriteFile(romty, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	testutil.Set(t, &findRomtyExecutable, func() (string, error) { return romty, nil })
	contents, err := pluginContents()
	if err != nil {
		t.Fatal(err)
	}
	plugin := filepath.Join(directory, "romty.mjs")
	harness := filepath.Join(directory, "harness.mjs")
	if err := os.WriteFile(plugin, contents, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(harness, []byte(strings.Replace(pluginHarness, "%q", jsString(plugin), 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(node, harness, api, reportsDirectory, strconv.Itoa(want))
	command.Env = append(os.Environ(), "ROMTY_TAB_ID=tab-1")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("node harness error = %v\n%s", err, output)
	}
	files, _ := filepath.Glob(filepath.Join(reportsDirectory, "report.*"))
	var reports []map[string]string
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var report map[string]string
		if err := json.Unmarshal(data, &report); err != nil {
			t.Fatalf("report %q: %v", data, err)
		}
		reports = append(reports, report)
	}
	return reports
}

// jsString quotes value as a JavaScript string literal.
func jsString(value string) string {
	quoted, _ := json.Marshal(value)
	return string(quoted)
}

func hookEvents(reports []map[string]string) []string {
	var events []string
	for _, report := range reports {
		events = append(events, report["hook_event_name"])
	}
	return events
}

// OpenCode 2 reports one execution outcome per turn, OpenCode 1 reports each
// hook, and both carry tool call IDs. A child session's events belong to its
// parent's subagent tool, so it cannot rebind the tab or end the parent's turn.
func TestOpenCodePluginReportsTheParentSessionLifecycle(t *testing.T) {
	for _, probe := range []struct {
		api, name   string
		events      []string
		toolUseOnly []string
	}{
		{
			api: "2", name: "OpenCode 2",
			events:      []string{"SessionStart", "UserPromptSubmit", "PreToolUse", "PermissionRequest", "PostToolUseFailure", "Interrupt", "Stop"},
			toolUseOnly: []string{"PreToolUse", "PermissionRequest", "PostToolUseFailure"},
		},
		{
			api: "1", name: "OpenCode 1",
			events:      []string{"UserPromptSubmit", "PreToolUse", "PermissionRequest", "Stop"},
			toolUseOnly: []string{"PreToolUse", "PermissionRequest"},
		},
	} {
		t.Run(probe.name, func(t *testing.T) {
			reports := runPluginHarness(t, probe.api, len(probe.events))
			// Detached reporters can finish out of order; the set and the tool IDs matter.
			if got := hookEvents(reports); !reflect.DeepEqual(sorted(got), sorted(probe.events)) {
				t.Fatalf("events = %v, want %v", got, probe.events)
			}
			for _, report := range reports {
				if report["session_id"] != "ses-1" {
					t.Fatalf("child session reported: %v", report)
				}
				if slices.Contains(probe.toolUseOnly, report["hook_event_name"]) && report["tool_use_id"] != "call-1" {
					t.Fatalf("%s tool_use_id = %q, want call-1", report["hook_event_name"], report["tool_use_id"])
				}
			}
		})
	}
}

func sorted(values []string) []string {
	return slices.Sorted(slices.Values(values))
}
