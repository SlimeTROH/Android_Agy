package service

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestCommandDiscoveryClassifiesDeduplicatesAndSorts(t *testing.T) {
	home, workspace := t.TempDir(), t.TempDir()
	config := filepath.Join(home, ".gemini", "config")
	write := func(root, path, content string) {
		t.Helper()
		file := filepath.Join(root, filepath.FromSlash(path), "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(config, "plugins/codex/skills/status", "---\nname: codex-status\ndescription: 'plugin: status'\nargument-hint: '[scope]'\n---\nbody ignored")
	write(config, "skills/disabled", "---\nname: disabled\ndescription: disabled\ndisable-slash-command: true\n---\n")
	write(config, "skills/inspect", "---\nname: report\ndescription: stale description\n---\n")
	write(workspace, ".gemini/skills/report", "\uFEFF---\r\nname: Report\r\ndescription: >-\r\n  Inspect the workspace\r\n  and report findings.\r\n---\r\nbody ignored")
	workspaceRoot := fileBoundary{anchor: workspace, path: workspace}
	commands := discoverCommands(home, workspaceRoot, []protocol.CommandInfo{
		{Name: "plan", Description: "native plan", ArgumentHint: "goal"},
		{Name: "swarm", Description: "native command"},
		{Name: "codex-status", Description: "native plugin duplicate"},
	})
	byName := make(map[string]protocol.CommandInfo)
	for i, command := range commands {
		if _, duplicate := byName[command.Name]; duplicate {
			t.Fatalf("duplicated command %q", command.Name)
		}
		byName[command.Name] = command
		if i > 0 && commands[i-1].Category > command.Category {
			t.Fatalf("command categories are out of order: %+v", commands)
		}
	}
	if len(commands) != len(builtInCommands)+3 || byName["/disabled"].Name != "" || byName["/report"].Name != "" {
		t.Fatalf("unexpected command catalog: %+v", commands)
	}
	if got := byName["/codex-status"]; got.Category != "plugin" || got.Source != "codex" || got.Description != "plugin: status" || got.ArgumentHint != "[scope]" {
		t.Fatalf("plugin metadata was lost: %+v", got)
	}
	if got := byName["/Report"]; got.Category != "skill" || got.Source != "工作区技能" || got.Description != "Inspect the workspace and report findings." {
		t.Fatalf("workspace override was lost: %+v", got)
	}
	if byName["/plan"].Description != "制定任务执行计划" || byName["/plan"].ArgumentHint != "goal" || byName["/swarm"].Category != "builtin" {
		t.Fatalf("native metadata was not merged: %+v", commands)
	}
}

func TestCommandsListUsesConfiguredWorkspace(t *testing.T) {
	workspace := t.TempDir()
	folder := filepath.Join(workspace, ".gemini", "skills", "workspace-fixture")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte("---\nname: workspace-fixture\ndescription: workspace fixture\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	d := &daemon{workspaces: []protocol.WorkspaceInfo{{Path: workspace}}}
	for _, command := range []struct {
		cwd   string
		found bool
	}{{cwd: "", found: true}, {cwd: workspace, found: true}, {cwd: t.TempDir(), found: false}} {
		result, err := d.dispatch(context.Background(), protocol.Envelope{
			Method: protocol.MethodCommandsList, Data: protocol.JSON(protocol.CommandsListRequest{CWD: command.cwd}),
		})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, item := range result.(protocol.CommandsList).Commands {
			found = found || item.Name == "/workspace-fixture"
		}
		if found != command.found {
			t.Fatalf("workspace command visibility for %q = %t, want %t", command.cwd, found, command.found)
		}
	}
}
