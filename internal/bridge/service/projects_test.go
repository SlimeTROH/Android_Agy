package service

import (
	"path/filepath"
	"testing"

	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestAggregateProjectsCountsSessionsAndIncludesEmptyProjects(t *testing.T) {
	root := t.TempDir()
	configured := filepath.Join(root, "configured")
	custom := filepath.Join(root, "custom")
	workspaces := []protocol.WorkspaceInfo{
		{Path: configured, Name: "Configured workspace"},
		{Path: filepath.Join(root, "zero"), Name: "Empty workspace"},
	}
	desktop := []protocol.ProjectInfo{
		{ID: "desk-a", Name: "Desktop Alpha", Path: filepath.Join(root, "alpha"), Engine: protocol.EngineDesktop, SessionCount: 99},
		{ID: "desk-empty", Name: "Desktop Empty", Engine: protocol.EngineDesktop},
	}
	sessions := []protocol.SessionSummary{
		{ID: "a1", CWD: configured + string(filepath.Separator) + ".", Engine: protocol.EngineACP},
		{ID: "a2", CWD: configured, Engine: protocol.EngineACP},
		{ID: "a3", CWD: custom, Engine: protocol.EngineACP},
		{ID: "d1", ProjectID: "desk-a", Engine: protocol.EngineDesktop},
		{ID: "d2", ProjectID: "desk-unknown", ProjectName: "Recovered Project", Engine: protocol.EngineDesktop},
		{ID: "d3", ProjectID: "desk-a", Engine: protocol.EngineDesktop, Archived: true},
		{ID: "d4", ProjectID: "desk-empty", Engine: protocol.EngineDesktop, Status: protocol.StatusDeleted},
		{ID: "d5", Engine: protocol.EngineDesktop},
	}
	projects := aggregateProjects(workspaces, desktop, sessions)
	if len(projects) != 6 {
		t.Fatalf("expected configured, discovered and session-only projects: %+v", projects)
	}
	index := make(map[string]protocol.ProjectInfo)
	for _, project := range projects {
		index[project.ID] = project
	}
	for id, expected := range map[string]struct {
		name  string
		count int
	}{
		protocol.ACPProjectID(configured):                  {"Configured workspace", 2},
		protocol.ACPProjectID(custom):                      {"custom", 1},
		protocol.ACPProjectID(filepath.Join(root, "zero")): {"Empty workspace", 0},
		"desk-a":       {"Desktop Alpha", 1},
		"desk-unknown": {"Recovered Project", 1},
		"desk-empty":   {"Desktop Empty", 0},
	} {
		if got := index[id]; got.Name != expected.name || got.SessionCount != expected.count {
			t.Errorf("project %s: %+v, want %q (%d)", id, got, expected.name, expected.count)
		}
	}
}

func TestAggregateProjectsUsesOneRootAcrossNativeIDs(t *testing.T) {
	root := t.TempDir()
	projects := aggregateProjects([]protocol.WorkspaceInfo{{Path: root, Name: "Local"}},
		[]protocol.ProjectInfo{{ID: "native-project", Name: "Desktop name", Path: root, Engine: protocol.EngineDesktop}},
		[]protocol.SessionSummary{
			{ID: "historical", ProjectID: "native-project", Engine: protocol.EngineDesktop, ProjectPath: root, CWD: filepath.Join(root, "nested")},
			{ID: "new", CWD: root, Engine: protocol.EngineACP},
		})
	if len(projects) != 1 || projects[0].ID != "native-project" || projects[0].Path != root || projects[0].SessionCount != 2 {
		t.Fatalf("did not merge shared workspace projects: %+v", projects)
	}
}
