package service

import (
	"bufio"
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/androidagy/androidagy/pkg/protocol"
	"go.yaml.in/yaml/v3"
)

const commandSource = "Antigravity"

var builtInCommands = []protocol.CommandInfo{
	{Name: "/plan", Description: "制定任务执行计划"},
	{Name: "/goal", Description: "设置并跟踪当前任务目标"},
	{Name: "/compact", Description: "压缩会话上下文"},
	{Name: "/schedule", Description: "安排后续任务的执行时间"},
	{Name: "/browser", Description: "使用浏览器访问页面"},
	{Name: "/grill-me", Description: "通过连续提问澄清需求和决策"},
	{Name: "/teamwork", Description: "使用多智能体协作处理任务"},
	{Name: "/learn", Description: "学习并记录项目中的工作经验"},
	{Name: "/boost", Description: "加速推进当前任务"},
	{Name: "/plugin", Description: "查看和管理插件"},
	{Name: "/automation", Description: "查看和管理自动化任务"},
}

func (d *daemon) commandsList(ctx context.Context, request protocol.Envelope) (protocol.CommandsList, error) {
	var input protocol.CommandsListRequest
	if err := payload(request, &input); err != nil {
		return protocol.CommandsList{}, err
	}
	var workspace fileBoundary
	var native []protocol.CommandInfo
	if request.SessionID != "" {
		summary, err := d.fileSession(ctx, request.SessionID)
		if err != nil {
			return protocol.CommandsList{}, err
		}
		workspace = d.workspaceBoundary(summary)
		native = d.acp.AvailableCommands(summary.ID)
	} else if input.CWD != "" {
		workspace = d.configuredWorkspace(input.CWD)
	} else if len(d.workspaces) != 0 {
		workspace = d.configuredWorkspace(d.workspaces[0].Path)
	}

	home, _ := os.UserHomeDir()
	commands := discoverCommands(home, workspace, native)
	return protocol.CommandsList{Commands: commands}, nil
}

func discoverCommands(home string, workspace fileBoundary, native []protocol.CommandInfo) []protocol.CommandInfo {
	commands := make([]protocol.CommandInfo, 0, len(builtInCommands)+len(native))
	seen := make(map[string]int)
	add := func(command protocol.CommandInfo) {
		name := strings.TrimPrefix(strings.TrimSpace(command.Name), "/")
		if name == "" || strings.IndexFunc(name, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("-_.:", r)
		}) >= 0 {
			return
		}
		command.Name = "/" + name
		key := strings.ToLower(command.Name)
		if index, exists := seen[key]; exists {
			if commands[index].ArgumentHint == "" {
				commands[index].ArgumentHint = command.ArgumentHint
			}
			return
		}
		seen[key] = len(commands)
		commands = append(commands, command)
	}
	for _, command := range builtInCommands {
		command.Category, command.Source = "builtin", commandSource
		add(command)
	}
	if workspace.path != "" {
		if root, err := workspace.open(); err == nil {
			scanSkills(root.FS(), ".gemini/skills/*/SKILL.md", "skill", "工作区技能", add)
			_ = root.Close()
		}
	}
	if home != "" {
		if root, err := os.OpenRoot(filepath.Join(home, ".gemini", "config")); err == nil {
			scanSkills(root.FS(), "skills/*/SKILL.md", "skill", "用户技能", add)
			scanSkills(root.FS(), "plugins/*/skills/*/SKILL.md", "plugin", "", add)
			_ = root.Close()
		}
	}
	for _, command := range native {
		command.Category, command.Source = "builtin", commandSource
		add(command)
	}
	sort.Slice(commands, func(i, j int) bool {
		if commands[i].Category != commands[j].Category {
			return commands[i].Category < commands[j].Category
		}
		return strings.ToLower(commands[i].Name) < strings.ToLower(commands[j].Name)
	})
	return commands
}

func scanSkills(root fs.FS, pattern, category, source string, add func(protocol.CommandInfo)) {
	matches, _ := fs.Glob(root, pattern)
	for _, path := range matches {
		if info, err := fs.Stat(root, path); err != nil || !info.Mode().IsRegular() {
			continue
		}
		file, err := root.Open(path)
		if err != nil {
			continue
		}
		info, err := file.Stat()
		if err == nil && info.Mode().IsRegular() {
			if command, ok := readCommandFrontmatter(file); ok {
				command.Category, command.Source = category, source
				if category == "plugin" {
					command.Source = strings.Split(path, "/")[1]
				}
				add(command)
			}
		}
		_ = file.Close()
	}
}

func readCommandFrontmatter(file io.Reader) (protocol.CommandInfo, bool) {
	var command protocol.CommandInfo
	scanner := bufio.NewScanner(io.LimitReader(file, 64<<10))
	if !scanner.Scan() || strings.TrimSpace(strings.TrimPrefix(scanner.Text(), "\uFEFF")) != "---" {
		return command, false
	}
	var frontmatter strings.Builder
	for scanner.Scan() {
		if strings.TrimRight(scanner.Text(), " \t") == "---" {
			var metadata struct {
				Name         string `yaml:"name"`
				Description  string `yaml:"description"`
				ArgumentHint string `yaml:"argument-hint"`
				Disabled     bool   `yaml:"disable-slash-command"`
			}
			if err := yaml.Unmarshal([]byte(frontmatter.String()), &metadata); err != nil || metadata.Disabled || metadata.Name == "" {
				return command, false
			}
			return protocol.CommandInfo{
				Name: metadata.Name, Description: strings.TrimSpace(metadata.Description),
				ArgumentHint: strings.TrimSpace(metadata.ArgumentHint),
			}, true
		}
		frontmatter.WriteString(scanner.Text())
		frontmatter.WriteByte('\n')
	}
	return command, false
}
