package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/androidagy/androidagy/pkg/protocol"
)

func TestFilesListAndDownloadApprovedRoots(t *testing.T) {
	workspace := t.TempDir()
	outside := t.TempDir()
	home := t.TempDir()
	state := filepath.Join(workspace, ".androidagy", "bridge")
	const contents = "file-transfer-fixture"
	write := func(path string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	output := write(filepath.Join(workspace, "nested", "output.txt"))
	secret := write(filepath.Join(outside, "private.txt"))
	vps := write(filepath.Join(workspace, ".androidagy", "vps.json"))
	artifact := write(filepath.Join(home, ".gemini", "antigravity", "brain", "session-1", "output.txt"))
	otherArtifact := write(filepath.Join(home, ".gemini", "antigravity", "brain", "session-2", "output.txt"))
	sessionUpload := write(filepath.Join(state, "uploads", "session-1", "output.txt"))
	otherUpload := write(filepath.Join(state, "uploads", "session-2", "output.txt"))
	uploaded := make(chan struct{}, 8)
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/host/attachments" ||
			r.Header.Get("Authorization") != "Bearer fixture-secret" || r.Header.Get(protocol.HeaderHostID) != "fixture-host" ||
			r.Header.Get("X-AGY-Filename") != "output.txt" || r.ContentLength != int64(len(contents)) {
			t.Error("unexpected reverse upload request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != contents {
			t.Errorf("unexpected staged bytes: %q, %v", body, err)
		}
		uploaded <- struct{}{}
		_ = json.NewEncoder(w).Encode(protocol.AttachmentRef{
			ID: "fixture-id", Name: "output.txt", Kind: "file", MimeType: "text/plain",
			Size: int64(len(contents)), DownloadURL: "/api/v1/client/attachments/fixture-id",
		})
	}))
	defer relay.Close()
	d := &daemon{
		desktopHome: home, workspaces: []protocol.WorkspaceInfo{{Path: workspace}},
		attachments: newAttachmentDownloader(relay.URL, identity{ID: "fixture-host", Secret: "fixture-secret"}, state),
	}
	session := protocol.SessionSummary{ID: "session-1", Engine: protocol.EngineACP, CWD: workspace}
	listing, err := d.listFiles(session, "")
	if err != nil || listing.Root != workspace || listing.CurrentPath != "" || len(listing.Entries) != 1 ||
		listing.Entries[0].Path != "nested" || listing.Entries[0].Kind != "directory" {
		t.Fatalf("unexpected root listing: %+v, %v", listing, err)
	}
	listing, err = d.listFiles(session, "nested")
	if err != nil || listing.CurrentPath != "nested" || len(listing.Entries) != 1 ||
		listing.Entries[0].Path != "nested/output.txt" || listing.Entries[0].Size != int64(len(contents)) {
		t.Fatalf("unexpected directory listing: %+v, %v", listing, err)
	}
	fileURLPath := filepath.ToSlash(output)
	if runtime.GOOS == "windows" {
		fileURLPath = "/" + fileURLPath
	}
	for _, path := range []string{"nested/output.txt", output, (&url.URL{Scheme: "file", Path: fileURLPath}).String(), artifact, sessionUpload} {
		ref, err := d.downloadFile(context.Background(), session, path)
		if err != nil || ref.ID != "fixture-id" || ref.DownloadURL == "" || ref.LocalPath != "" {
			t.Fatalf("download %q: %+v, %v", path, ref, err)
		}
	}
	for _, path := range []string{"../private.txt", "nested/../nested/output.txt", ".androidagy/vps.json", secret, vps, otherArtifact, otherUpload} {
		_, err := d.downloadFile(context.Background(), session, path)
		var explicit codedError
		if !errors.As(err, &explicit) || explicit.code != protocol.CodeForbidden {
			t.Fatalf("download %q was not forbidden: %v", path, err)
		}
	}
	for _, path := range []string{"../", ".androidagy", workspace} {
		_, err := d.listFiles(session, path)
		var explicit codedError
		if !errors.As(err, &explicit) || explicit.code != protocol.CodeForbidden {
			t.Fatalf("list %q was not forbidden: %v", path, err)
		}
	}
	session.CWD = outside
	if _, err := d.downloadFile(context.Background(), session, "private.txt"); err == nil {
		t.Fatal("unapproved ACP CWD was readable")
	}
	if got := len(uploaded); got != 5 {
		t.Fatalf("expected five authorized uploads, got %d", got)
	}
}

func TestFilesRejectSymlinksAndOversize(t *testing.T) {
	workspace := t.TempDir()
	file, err := os.Create(filepath.Join(workspace, "oversize.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(protocol.MaxAttachmentBytes + 1); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if err := os.WriteFile(filepath.Join(out, "outside.txt"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(workspace, "link")
	if err := os.Symlink(out, link); err != nil {
		if runtime.GOOS != "windows" {
			t.Fatalf("create directory symlink: %v", err)
		}
		// Junctions exercise Windows containment without symlink privileges.
		command := exec.Command("powershell.exe", "-NoProfile", "-Command",
			`New-Item -ItemType Junction -Path $env:AGY_TEST_LINK -Target $env:AGY_TEST_TARGET -ErrorAction Stop | Out-Null`)
		command.Env = append(os.Environ(), "AGY_TEST_LINK="+link, "AGY_TEST_TARGET="+out)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("create directory junction: %v: %s", err, output)
		}
	}
	d := &daemon{workspaces: []protocol.WorkspaceInfo{{Path: workspace}},
		attachments: newAttachmentDownloader("", identity{}, t.TempDir())}
	session := protocol.SessionSummary{ID: "session-1", Engine: protocol.EngineACP, CWD: workspace}
	listing, err := d.listFiles(session, "")
	if err != nil || len(listing.Entries) != 1 || listing.Entries[0].Name != "oversize.bin" {
		t.Fatalf("symlink appeared in root listing: %+v, %v", listing, err)
	}
	if _, err := d.listFiles(session, "link"); err == nil {
		t.Fatal("listed directory through an outside symlink")
	}
	for path, want := range map[string]string{"link/outside.txt": protocol.CodeForbidden, "oversize.bin": protocol.CodePayloadTooLarge} {
		_, err := d.downloadFile(context.Background(), session, path)
		var explicit codedError
		if !errors.As(err, &explicit) || explicit.code != want {
			t.Fatalf("download %q gave %v, want %s", path, err, want)
		}
	}
}
