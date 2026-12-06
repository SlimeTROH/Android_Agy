package service

import (
	"context"
	"path/filepath"
	"sort"
	"strings"

	"github.com/androidagy/androidagy/pkg/protocol"
)

func (d *daemon) projects(ctx context.Context) protocol.ProjectList {
	sessions := d.sessions(ctx)
	desktopProjects, _ := d.desktop.Projects(ctx)
	return protocol.ProjectList{Projects: aggregateProjects(d.workspaces, desktopProjects, sessions.Sessions)}
}

func projectSummary(summary protocol.SessionSummary, workspaces []protocol.WorkspaceInfo) protocol.SessionSummary {
	if summary.Engine != protocol.EngineACP || summary.CWD == "" {
		return summary
	}
	if summary.ProjectPath == "" {
		summary.ProjectPath = summary.CWD
	}
	if summary.ProjectID == "" {
		summary.ProjectID = protocol.ACPProjectID(summary.ProjectPath)
	}
	if summary.ProjectName == "" {
		summary.ProjectName = filepath.Base(filepath.Clean(summary.ProjectPath))
	}
	for _, workspace := range workspaces {
		if protocol.ACPProjectID(workspace.Path) == protocol.ACPProjectID(summary.ProjectPath) && workspace.Name != "" {
			summary.ProjectName = workspace.Name
			break
		}
	}
	return summary
}

func (d *daemon) selectedProject(ctx context.Context, id string) protocol.ProjectInfo {
	if id == "" {
		return protocol.ProjectInfo{}
	}
	projects, _ := d.desktop.Projects(ctx)
	for _, project := range projects {
		if project.ID == id || (project.Path != "" && protocol.ACPProjectID(project.Path) == id) {
			return project
		}
	}
	for _, workspace := range d.workspaces {
		if protocol.ACPProjectID(workspace.Path) == id {
			return protocol.ProjectInfo{ID: id, Name: workspace.Name, Path: workspace.Path, Engine: protocol.EngineACP}
		}
	}
	return protocol.ProjectInfo{}
}

func aggregateProjects(workspaces []protocol.WorkspaceInfo, desktopProjects []protocol.ProjectInfo, sessions []protocol.SessionSummary) []protocol.ProjectInfo {
	type projectKey struct {
		engine protocol.Engine
		id     string
	}
	projects := make(map[projectKey]protocol.ProjectInfo, len(workspaces)+len(desktopProjects))
	byPath := make(map[string]projectKey)
	byNativeID := make(map[projectKey]projectKey)
	add := func(project protocol.ProjectInfo, count int) {
		if project.ID == "" {
			return
		}
		native := projectKey{project.Engine, project.ID}
		key := native
		path := protocol.ACPProjectID(project.Path)
		if alias, ok := byNativeID[native]; ok {
			key = alias
		} else if alias, ok := byPath[path]; path != "" && ok {
			key = alias
		}
		byNativeID[native] = key
		if path != "" {
			byPath[path] = key
		}
		current, exists := projects[key]
		if !exists {
			current = project
			current.SessionCount = 0
		}
		if current.Name == "" {
			current.Name = project.Name
		}
		if current.Path == "" {
			current.Path = project.Path
		}
		current.SessionCount += count
		projects[key] = current
	}
	for _, project := range desktopProjects {
		add(project, 0)
	}
	for _, workspace := range workspaces {
		add(protocol.ProjectInfo{
			ID: protocol.ACPProjectID(workspace.Path), Name: workspace.Name, Path: workspace.Path, Engine: protocol.EngineACP,
		}, 0)
	}
	for _, session := range sessions {
		if session.Archived || session.Status == protocol.StatusDeleted {
			continue
		}
		session = projectSummary(session, workspaces)
		path := session.ProjectPath
		if path == "" {
			path = session.CWD
		}
		add(protocol.ProjectInfo{
			ID: session.ProjectID, Name: session.ProjectName, Path: path, Engine: session.Engine,
		}, 1)
	}
	result := make([]protocol.ProjectInfo, 0, len(projects))
	for _, project := range projects {
		if project.Name == "" {
			if project.Path != "" {
				project.Name = filepath.Base(project.Path)
			} else {
				project.Name = project.ID
			}
		}
		result = append(result, project)
	}
	sort.Slice(result, func(i, j int) bool {
		a, b := result[i], result[j]
		if a.Engine == b.Engine {
			nameA, nameB := strings.ToLower(a.Name), strings.ToLower(b.Name)
			if nameA == nameB {
				return a.ID < b.ID
			}
			return nameA < nameB
		}
		return a.Engine < b.Engine
	})
	return result
}
