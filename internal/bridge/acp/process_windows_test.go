package acp

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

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
