package desktop

import (
	"context"
	"net/url"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

const outsideProject = "outside-of-project"

type desktopProject struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Resources struct {
		Folders []struct {
			URI string `json:"folderUri"`
		} `json:"resources"`
	} `json:"projectResources"`
}

func (project desktopProject) info() protocol.ProjectInfo {
	result := protocol.ProjectInfo{ID: project.ID, Name: project.Name, Engine: protocol.EngineDesktop}
	for _, resource := range project.Resources.Folders {
		if path := projectFolder(resource.URI); path != "" {
			result.Path = path
			break
		}
	}
	if result.Name == "" && result.Path != "" {
		result.Name = filepath.Base(result.Path)
	}
	return result
}

func projectFolder(value string) string {
	uri, err := url.Parse(value)
	if err != nil || uri.Scheme != "file" || uri.User != nil || (uri.Host != "" && !strings.EqualFold(uri.Host, "localhost")) ||
		uri.RawQuery != "" || uri.Fragment != "" || strings.IndexByte(uri.Path, 0) >= 0 {
		return ""
	}
	path := uri.Path
	if runtime.GOOS == "windows" && len(path) >= 3 && path[0] == '/' && path[2] == ':' {
		path = path[1:]
	}
	path = filepath.FromSlash(path)
	if !filepath.IsAbs(path) {
		return ""
	}
	return filepath.Clean(path)
}

// Projects discovers the projects exposed by the active Desktop language server.
// The bridge adds counts from its combined active session list.
func (c *Client) Projects(ctx context.Context) ([]protocol.ProjectInfo, error) {
	index, err := c.projectIndex(ctx)
	if err != nil {
		return nil, err
	}
	projects := make([]protocol.ProjectInfo, 0, len(index))
	for _, project := range index {
		projects = append(projects, project)
	}
	slices.SortFunc(projects, func(a, b protocol.ProjectInfo) int {
		if byName := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); byName != 0 {
			return byName
		}
		return strings.Compare(a.ID, b.ID)
	})
	return projects, nil
}

func (c *Client) projectIndex(ctx context.Context) (map[string]protocol.ProjectInfo, error) {
	c.projectsMu.Lock()
	defer c.projectsMu.Unlock()
	if time.Since(c.projectsChecked) < discoveryInterval {
		return c.projects, c.projectsErr
	}
	projects, err := c.discoverProjects(ctx)
	// A cancelled project lookup should not poison later callers' cache.
	if ctx.Err() == nil {
		c.projectsChecked = time.Now()
		c.projectsErr = err
		if err == nil {
			c.projects = projects
		}
	}
	return c.projects, err
}

func (c *Client) discoverProjects(ctx context.Context) (map[string]protocol.ProjectInfo, error) {
	var response struct {
		IDs []string `json:"projectIds"`
	}
	if err := c.rpc(ctx, languageService, "ListProjects", struct{}{}, &response, true); err != nil {
		return nil, err
	}
	projects := make(map[string]protocol.ProjectInfo, len(response.IDs))
	for ids := range slices.Chunk(response.IDs, 50) {
		request := struct {
			IDs []string `json:"ids"`
		}{IDs: ids}
		var result struct {
			Projects []desktopProject `json:"projects"`
		}
		if err := c.rpc(ctx, languageService, "ReadProjects", request, &result, true); err != nil {
			return nil, err
		}
		for _, project := range result.Projects {
			if project.ID != "" && project.ID != outsideProject {
				projects[project.ID] = project.info()
			}
		}
	}
	return projects, nil
}

func applyProject(summary protocol.SessionSummary, index map[string]protocol.ProjectInfo) protocol.SessionSummary {
	if match, ok := index[summary.ProjectID]; ok {
		summary.ProjectName = match.Name
		summary.ProjectPath = match.Path
		summary.CWD = match.Path
	}
	return summary
}

func (c *Client) resolveProject(ctx context.Context, summary protocol.SessionSummary) protocol.SessionSummary {
	if summary.ProjectID != "" {
		index, _ := c.projectIndex(ctx)
		return applyProject(summary, index)
	}
	return summary
}
