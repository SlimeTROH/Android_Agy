package acp

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/androidagy/androidagy/pkg/protocol"
)

type childProcess struct {
	cmd  *exec.Cmd
	kill func()
	once sync.Once
}

func (process *childProcess) terminate() {
	process.once.Do(process.kill)
}

func startChild(cmd *exec.Cmd) (*childProcess, error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	kill, err := childTree(cmd)
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		return nil, err
	}
	return &childProcess{cmd: cmd, kill: kill}, nil
}

func (m *Manager) Available() error {
	_, err := resolveCommand(m.config.Command)
	return err
}

func resolveCommand(configured string) (string, error) {
	if configured == "" {
		configured = "agy"
	}
	path, err := exec.LookPath(configured)
	if err != nil {
		return "", fmt.Errorf("%w: locate %s: %v", ErrUnavailable, configured, err)
	}
	return path, nil
}

func (m *Manager) command(args ...string) (*exec.Cmd, error) {
	path, err := resolveCommand(m.config.Command)
	if err != nil {
		return nil, err
	}
	cmd, err := platformCommand(path, args...)
	if err != nil {
		return nil, err
	}
	cmd.Stderr = m.config.Stderr
	cmd.Env = append(os.Environ(), m.config.Env...)
	if m.config.HomeDir != "" {
		home, err := filepath.Abs(m.config.HomeDir)
		if err != nil {
			return nil, err
		}
		local := filepath.Join(home, "local")
		roaming := filepath.Join(home, "roaming")
		temp := filepath.Join(home, "tmp")
		for _, dir := range []string{local, roaming, temp} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, err
			}
		}
		cmd.Env = append(cmd.Env, "HOME="+home, "USERPROFILE="+home, "APPDATA="+roaming,
			"LOCALAPPDATA="+local, "XDG_CONFIG_HOME="+filepath.Join(home, "config"),
			"XDG_CACHE_HOME="+filepath.Join(home, "cache"), "XDG_DATA_HOME="+filepath.Join(home, "data"),
			"TMP="+temp, "TEMP="+temp, "TMPDIR="+temp)
	}
	return cmd, nil
}

const modelsCacheTTL = 5 * time.Minute

func (m *Manager) Models(ctx context.Context) ([]protocol.ModelInfo, error) {
	m.modelsMu.Lock()
	defer m.modelsMu.Unlock()
	if time.Since(m.modelsCachedAt) < modelsCacheTTL {
		return slices.Clone(m.models), nil
	}
	models, err := m.fetchModels(ctx)
	if err != nil {
		if len(m.models) > 0 {
			return slices.Clone(m.models), nil
		}
		return nil, err
	}
	m.models, m.modelsCachedAt = models, time.Now()
	return slices.Clone(models), nil
}

func (m *Manager) fetchModels(ctx context.Context) ([]protocol.ModelInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cmd, err := m.command("models")
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	process, err := startChild(cmd)
	if err != nil {
		return nil, fmt.Errorf("%w: start agy models: %v", ErrUnavailable, err)
	}
	finished := make(chan error, 1)
	go func() { finished <- cmd.Wait() }()
	select {
	case err = <-finished:
		process.terminate()
		if err != nil {
			return nil, fmt.Errorf("%w: agy models: %v", ErrUnavailable, err)
		}
	case <-ctx.Done():
		process.terminate()
		<-finished
		return nil, ctx.Err()
	}
	models, err := parseModels(&out)
	if err != nil {
		return nil, fmt.Errorf("%w: parse agy models: %v", ErrUnavailable, err)
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("%w: agy models returned no models", ErrUnavailable)
	}
	return models, nil
}

func parseModels(output io.Reader) ([]protocol.ModelInfo, error) {
	models := make([]protocol.ModelInfo, 0)
	seen := make(map[string]bool)
	scanner := bufio.NewScanner(output)
	for scanner.Scan() {
		line := strings.TrimPrefix(scanner.Text(), "\ufeff")
		id, name, ok := strings.Cut(line, "\t")
		id, name = strings.TrimSpace(id), strings.TrimSpace(name)
		if ok && id != "" && name != "" && !seen[id] {
			models = append(models, protocol.ModelInfo{ID: id, Name: name, Engine: protocol.EngineACP})
			seen[id] = true
		}
	}
	return models, scanner.Err()
}
