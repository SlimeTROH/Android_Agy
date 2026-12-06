package service

import (
	"context"
	"io"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestAttachmentDownloaderUsesRelayMetadataAndConfinesPath(t *testing.T) {
	const contents = "attached document bytes"
	host := identity{ID: "desktop-host", Secret: "test-host-secret"}
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get(protocol.HeaderHostID) != host.ID ||
			r.Header.Get("Authorization") != "Bearer "+host.Secret {
			t.Errorf("unexpected authenticated relay request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "invalid host", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": `..\other\文档?.txt`}))
		length := len(contents)
		switch r.URL.Path {
		case "/api/v1/attachments/truncated":
			length++
		case "/api/v1/attachments/huge":
			length = protocol.MaxAttachmentBytes + 1
		case "/api/v1/attachments/known-ref":
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(length))
		_, _ = io.WriteString(w, contents)
	}))
	t.Cleanup(relay.Close)

	stateDir, workspace := t.TempDir(), t.TempDir()
	downloader := newAttachmentDownloader(relay.URL, host, stateDir)
	summary := protocol.SessionSummary{ID: "known-session", CWD: workspace, Engine: protocol.EngineACP}
	untrusted := protocol.AttachmentRef{
		ID: "known-ref", Name: "spoofed.jpg", MimeType: "image/jpeg", Kind: protocol.AttachmentImage, Size: 1,
		LocalPath: filepath.Join(t.TempDir(), "spoofed-target"),
	}
	files, err := downloader.save(context.Background(), summary, []protocol.AttachmentRef{untrusted})
	if err != nil || len(files) != 1 {
		t.Fatalf("save attachments: %v, %v", files, err)
	}
	got := files[0]
	wantDirectory := filepath.Join(workspace, ".androidagy-uploads", summary.ID)
	if got.Name != "文档_.txt" || got.MimeType != "text/plain" || got.Kind != protocol.AttachmentFile || got.Size != int64(len(contents)) ||
		filepath.Dir(got.LocalPath) != wantDirectory || !strings.HasSuffix(got.LocalPath, "-文档_.txt") {
		t.Fatalf("did not use relay metadata and workspace path: %+v", got)
	}
	if data, err := os.ReadFile(got.LocalPath); err != nil || string(data) != contents {
		t.Fatalf("attached content = %q, error %v", data, err)
	}
	if _, err := os.Stat(untrusted.LocalPath); !os.IsNotExist(err) {
		t.Fatalf("claimed localPath was touched: %v", err)
	}
	for _, rejected := range []string{"truncated", "huge", "missing"} {
		if _, err := downloader.save(context.Background(), summary, []protocol.AttachmentRef{{ID: rejected}}); err == nil {
			t.Fatalf("accepted invalid download %q", rejected)
		}
	}
	if _, err := downloader.save(context.Background(), summary, []protocol.AttachmentRef{untrusted, {ID: "missing"}}); err == nil {
		t.Fatal("accepted a partially unavailable attachment batch")
	}
	if entries, err := os.ReadDir(wantDirectory); err != nil || len(entries) != 1 {
		t.Fatalf("a failed download left a local file: %v, %v", entries, err)
	}

	blockedWorkspace := t.TempDir()
	if err := os.WriteFile(filepath.Join(blockedWorkspace, ".androidagy-uploads"), []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	summary.CWD = blockedWorkspace
	summary.ID = `..\..\outside`
	files, err = downloader.save(context.Background(), summary, []protocol.AttachmentRef{untrusted})
	if err != nil || len(files) != 1 {
		t.Fatalf("save with workspace fallback: %v, %v", files, err)
	}
	fallback := filepath.Join(stateDir, "uploads", sessionDirectoryName(summary.ID))
	if filepath.Dir(files[0].LocalPath) != fallback {
		t.Fatalf("unsafe fallback path: %s, want %s", files[0].LocalPath, fallback)
	}
	if err := validateAttachmentIDs([]protocol.AttachmentRef{{ID: "../other"}}); err == nil {
		t.Fatal("traversal ID accepted")
	}
	if err := validateAttachmentIDs([]protocol.AttachmentRef{{ID: "duplicate"}, {ID: "duplicate"}}); err == nil {
		t.Fatal("duplicate ID accepted")
	}
}

func TestWorkspaceLessDesktopUploadsPreferExistingBrainDirectory(t *testing.T) {
	home, state := t.TempDir(), t.TempDir()
	downloader := newAttachmentDownloader("", identity{}, state)
	downloader.desktopHome = home
	summary := protocol.SessionSummary{ID: "desktop-session", Engine: protocol.EngineDesktop}
	brain := filepath.Join(home, ".gemini", "antigravity", "brain")
	session := filepath.Join(brain, summary.ID)
	if err := os.MkdirAll(session, 0700); err != nil {
		t.Fatal(err)
	}
	directory, err := downloader.directory(summary)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := directory.Name(), filepath.Join(session, ".user_uploaded"); got != want {
		t.Errorf("Desktop upload directory = %q, want %q", got, want)
	}
	if err := directory.Close(); err != nil {
		t.Fatal(err)
	}

	summary.ID = "missing-session"
	directory, err = downloader.directory(summary)
	if err != nil {
		t.Fatal(err)
	}
	defer directory.Close()
	if got, want := directory.Name(), filepath.Join(state, "uploads", summary.ID); got != want {
		t.Errorf("fallback upload directory = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(brain, summary.ID)); !os.IsNotExist(err) {
		t.Fatalf("missing Desktop conversation directory was created: %v", err)
	}
}
