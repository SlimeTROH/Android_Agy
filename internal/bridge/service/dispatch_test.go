package service

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/androidagy/androidagy/internal/bridge/acp"
	"github.com/androidagy/androidagy/internal/bridge/desktop"
	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestModelsListFallsBackToDesktop(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/product.v1.ConversationService/ListConversations":
			_, _ = io.WriteString(w, `{"conversations":[]}`)
		case "/exa.language_server_pb.LanguageServerService/GetAvailableModels":
			_, _ = io.WriteString(w, `{"response":{"models":{"model-high":{"displayName":"Model (High)"}}}}`)
		default:
			http.NotFound(w, req)
		}
	}))
	defer server.Close()

	home := t.TempDir()
	hubDir := filepath.Join(home, ".gemini", "antigravity", "daemon")
	if err := os.MkdirAll(hubDir, 0700); err != nil {
		t.Fatal(err)
	}
	hub := protocol.JSON(map[string]any{
		"pid": os.Getpid(), "httpPort": server.Listener.Addr().(*net.TCPAddr).Port, "csrfToken": "fixture-csrf",
	})
	if err := os.WriteFile(filepath.Join(hubDir, "hub_test.json"), hub, 0600); err != nil {
		t.Fatal(err)
	}
	manager, err := acp.New(acp.Config{Command: filepath.Join(home, "missing-agy")})
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	d := &daemon{acp: manager, desktop: desktop.New(home)}
	result, err := d.dispatch(t.Context(), protocol.Envelope{Method: protocol.MethodModelsList})
	want := protocol.ModelInfo{ID: "model-high", Name: "Model (High)", Engine: protocol.EngineDesktop}
	if list, ok := result.(protocol.ModelList); err != nil || !ok || len(list.Models) != 1 || list.Models[0] != want {
		t.Fatalf("models.list fallback = %+v, %v; want %+v", result, err, want)
	}
}
