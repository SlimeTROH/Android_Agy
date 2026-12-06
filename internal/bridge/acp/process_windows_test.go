package acp

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWindowsCommandDoesNotCreateConsole(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ComSpec", executable)
	for _, test := range []struct {
		name string
		path string
	}{
		{name: "direct executable", path: executable},
		{name: "command shim", path: filepath.Join(t.TempDir(), "agy.cmd")},
	} {
		t.Run(test.name, func(t *testing.T) {
			cmd, err := platformCommand(test.path, "models")
			if err != nil {
				t.Fatal(err)
			}
			if cmd.SysProcAttr == nil || cmd.SysProcAttr.CreationFlags&0x08000000 == 0 {
				t.Fatalf("CREATE_NO_WINDOW absent from attributes: %+v", cmd.SysProcAttr)
			}
		})
	}
}

func TestWindowsAgyShimPrefersSiblingExecutable(t *testing.T) {
	root := t.TempDir()
	shim := filepath.Join(root, "ShIm", "AGY.CMD")
	executable := filepath.Join(root, "bin", "agy.exe")
	for _, path := range []string{shim, executable} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	cmd, err := platformCommand(shim, "acp", "--stdio")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(cmd.Path, executable) || !slices.Equal(cmd.Args[1:], []string{"acp", "--stdio"}) ||
		cmd.SysProcAttr == nil || cmd.SysProcAttr.CmdLine != "" || cmd.SysProcAttr.CreationFlags&0x08000000 == 0 {
		t.Fatalf("expected direct agy executable with no console, got path %q, args %q, attributes %+v",
			cmd.Path, cmd.Args, cmd.SysProcAttr)
	}
}

func TestWindowsShim(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(t.TempDir(), "agy 桥接 shim.cmd")
	if err := os.WriteFile(shim, []byte("@echo off\r\n\"%ANDROIDAGY_MOCK_EXE%\" %*\r\nexit /b %errorlevel%\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	manager, err := New(Config{Command: shim, Env: []string{
		"ANDROIDAGY_TEST_MOCK_ACP=1",
		"ANDROIDAGY_MOCK_EXE=" + executable,
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	models, err := manager.Models(ctx)
	if err != nil || len(models) != 1 || models[0].Name != "Mock 模型" {
		t.Fatalf("models through .cmd shim: %#v, %v", models, err)
	}
}
