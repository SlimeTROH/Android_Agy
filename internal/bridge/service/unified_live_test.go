package service

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/androidagy/androidagy/internal/bridge/acp"
	"github.com/androidagy/androidagy/internal/bridge/desktop"
	"github.com/androidagy/androidagy/pkg/protocol"
	"github.com/gorilla/websocket"
)

func TestUnifiedDisposableConversation(t *testing.T) {
	if os.Getenv("AGY_SHARED_SMOKE") != "1" {
		t.Skip("set AGY_SHARED_SMOKE=1 to test a disposable session in the shared Desktop profile")
	}
	cli := os.Getenv("AGY_SMOKE_CLI")
	if cli == "" {
		t.Fatal("AGY_SMOKE_CLI must point to the installed agy executable")
	}
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	stateDir := filepath.Join(work, "bridge")
	cwd := filepath.Join(work, "conversation 一 % fixture")
	if err := os.Mkdir(cwd, 0700); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithTimeout(context.Background(), 90*time.Second)
	defer stop()
	desktopClient := desktop.New("")
	if err := desktopClient.Health(ctx); err != nil {
		t.Fatal(err)
	}
	seedDone := make(chan protocol.TimelineEvent, 1)
	// Carry the ACP registration into the bridge so this fixture tests a
	// resumed ACP session even though its transcript also appears in Desktop.
	seed, err := acp.New(acp.Config{
		Command: cli, AppDataDir: "antigravity", StatePath: filepath.Join(stateDir, "acp.json"),
		Emit: func(event protocol.TimelineEvent) {
			if event.Type == protocol.EventDone {
				seedDone <- event
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer seed.Close()
	created, err := seed.Create(ctx, protocol.SessionCreate{CWD: cwd, Title: "AndroidAgy disposable unified smoke", Mode: "plan"})
	if err != nil {
		t.Fatal(err)
	}
	// This is the only session this test may mutate. Register cleanup before any other RPC.
	id := created.ID
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := desktopClient.Delete(cleanup, id); err != nil {
			t.Errorf("delete disposable conversation %s: %v", id, err)
			return
		}
		if _, err := desktopClient.Get(cleanup, id); !errors.Is(err, desktop.ErrNotFound) {
			t.Errorf("disposable conversation %s still resolves after cleanup: %v", id, err)
			return
		}
		t.Log("Desktop DeleteConversation removed the disposable conversation")
	})
	if _, err := desktopClient.Get(ctx, id); err != nil {
		t.Fatalf("Desktop could not see the disposable ACP session: %v", err)
	}
	const seedText = "For the AndroidAgy seed fixture, reply only with SEED. Do not use tools."
	if err := seed.Send(ctx, id, seedText); err != nil {
		t.Fatal(err)
	}
	select {
	case event := <-seedDone:
		if event.Status == protocol.StatusError {
			t.Fatal("disposable seed turn failed")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var nativeCWD string
	waitFor(t, "disposable conversation in native session.list", func() bool {
		seed.InvalidateDiscovery()
		paths, err := seed.DiscoverCWDs(ctx)
		if err == nil {
			nativeCWD = paths[id]
		}
		return existingWorkspace(nativeCWD)
	})
	t.Logf("Native session/list resolved the disposable cwd %q", nativeCWD)
	if err := seed.Close(); err != nil {
		t.Fatal(err)
	}

	fallback := filepath.Join(work, "bridge-default")
	if err := os.Mkdir(fallback, 0700); err != nil {
		t.Fatal(err)
	}
	conn, hostID := connectDisposableBridge(t, root, stateDir, fallback, cli)
	defer conn.Close()
	smokeAssertSingleSession(t, conn, hostID, id)
	var history protocol.SessionDetail
	var live []protocol.TimelineEvent
	observe := func(frame protocol.Envelope) {
		if frame.Method == protocol.MethodTimelineEvent && frame.SessionID == id {
			var event protocol.TimelineEvent
			if err := json.Unmarshal(frame.Data, &event); err != nil {
				t.Fatal(err)
			}
			live = append(live, event)
		}
	}
	smokeCall(t, conn, hostID, id, protocol.MethodSessionsWatch, protocol.SessionGet{HistoryLimit: 100}, &history, observe)
	if history.Session.ID != id || protocol.ACPProjectID(history.Session.CWD) != protocol.ACPProjectID(nativeCWD) ||
		len(history.Session.AvailableModels) == 0 || len(history.Session.AvailableEfforts) == 0 ||
		len(history.Session.AvailableModes) == 0 || history.Session.ApprovalPolicy != protocol.ApprovalAsk {
		t.Fatalf("resumed conversation returned incomplete configuration: %+v", history.Session)
	}
	if historicalCount, liveCount := countUserPrompt(history.History, seedText), countUserPrompt(live, seedText); historicalCount != 1 || liveCount != 0 {
		t.Fatalf("historical prompt count=%d in %d history events, live count=%d", historicalCount, len(history.History), liveCount)
	}
	smokeAssertSingleSession(t, conn, hostID, id)
	smokeChangeConfiguration(t, conn, hostID, history.Session)
	var mode string
	for _, available := range history.Session.AvailableModes {
		if available != "" && available != history.Session.Mode {
			mode = available
			break
		}
	}
	if mode == "" {
		t.Fatal("disposable conversation did not advertise an alternate mode")
	}
	policy := protocol.ApprovalAuto
	var updated protocol.SessionSummary
	smokeCall(t, conn, hostID, id, protocol.MethodSessionsUpdate,
		protocol.SessionUpdate{Mode: &mode, ApprovalPolicy: &policy}, &updated)
	if updated.Mode != mode || updated.ApprovalPolicy != policy {
		t.Fatalf("unified mode or approval update was missing: mode=%q policy=%q", updated.Mode, updated.ApprovalPolicy)
	}
	// Restore the ask policy before submitting the disposable prompt.
	policy = protocol.ApprovalAsk
	smokeCall(t, conn, hostID, id, protocol.MethodSessionsUpdate,
		protocol.SessionUpdate{Mode: &history.Session.Mode, ApprovalPolicy: &policy}, &updated)

	const newText = "For the AndroidAgy handoff fixture, reply only with LIVE. Do not use tools."
	var accepted struct{}
	smokeCall(t, conn, hostID, id, protocol.MethodSessionsSend, protocol.SessionSend{Text: newText}, &accepted, observe)
	for !containsTurnDone(live) {
		var frame protocol.Envelope
		if err := conn.ReadJSON(&frame); err != nil {
			t.Fatalf("waiting for the disposable ACP turn: %v", err)
		}
		observe(frame)
	}
	// Give the Desktop watcher two polling intervals to see the ACP handoff.
	time.Sleep(1300 * time.Millisecond)
	var replay protocol.ReplayResponse
	smokeCall(t, conn, hostID, id, protocol.MethodEventsReplay, protocol.ReplayRequest{}, &replay)
	live = nil
	for _, frame := range replay.Events {
		observe(frame)
	}
	var completions int
	for _, event := range live {
		if event.Type == protocol.EventDone {
			completions++
			if event.Engine != protocol.EngineACP || event.Status != protocol.StatusIdle {
				t.Fatalf("unexpected unified completion: %+v", event)
			}
		}
	}
	if completions != 1 || countUserPrompt(live, newText) != 1 || countUserPrompt(live, seedText) != 0 {
		t.Fatalf("history leaked into live replay or a turn duplicated: completions=%d, new prompts=%d, old prompts=%d",
			completions, countUserPrompt(live, newText), countUserPrompt(live, seedText))
	}
	t.Log("Unified shared-store resume preserved history and exact cwd, updated mode and approval, deduplicated the session, and emitted one live turn")
}

func connectDisposableBridge(t *testing.T, root, stateDir, workspace, cli string) (*websocket.Conn, string) {
	t.Helper()
	dir := t.TempDir()
	address := freeAddress(t)
	origin := "http://" + address
	pairAddress := freeAddress(t)
	_, pairPort, _ := net.SplitHostPort(pairAddress)
	startBinary(t, root, dir, "bridge", "--mode", "direct", "--listen", address, "--public-url", origin,
		"--pair-port", pairPort, "--state-dir", stateDir, "--workspace", workspace, "--agy", cli)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second}
	var state struct {
		Online bool   `json:"online"`
		Code   string `json:"pairCode"`
	}
	waitFor(t, "disposable bridge pairing page", func() bool {
		status, _ := smokeHTTP(client, http.MethodGet, "http://"+pairAddress+"/pair/status", nil, nil, &state)
		return status == http.StatusOK && state.Online && state.Code != ""
	})
	var claim protocol.PairClaimResponse
	status, err := smokeHTTP(client, http.MethodPost, origin+"/api/v1/pair/claim", nil,
		protocol.PairClaimRequest{PairCode: state.Code, DeviceName: "Unified disposable smoke"}, &claim)
	if err != nil || status != http.StatusOK {
		t.Fatalf("disposable bridge pair claim: HTTP %d, %v", status, err)
	}
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	conn, _, err := dialer.Dial(claim.WSURL, http.Header{"Authorization": {"Bearer " + claim.DeviceToken}})
	if err != nil {
		t.Fatal(err)
	}
	return conn, claim.HostID
}

func smokeAssertSingleSession(t *testing.T, conn *websocket.Conn, hostID, sessionID string) {
	t.Helper()
	var list protocol.SessionsList
	smokeCall(t, conn, hostID, "", protocol.MethodSessionsList, nil, &list)
	seen := make(map[string]bool, len(list.Sessions))
	for _, session := range list.Sessions {
		if seen[session.ID] {
			t.Fatal("sessions.list returned a duplicate ID")
		}
		seen[session.ID] = true
	}
	if !seen[sessionID] {
		t.Fatal("sessions.list did not include the disposable shared session")
	}
}

func countUserPrompt(events []protocol.TimelineEvent, prompt string) int {
	count := 0
	for _, event := range events {
		if event.Type == protocol.EventUserMessage && strings.Contains(event.Text, prompt) {
			count++
		}
	}
	return count
}

func containsTurnDone(events []protocol.TimelineEvent) bool {
	for _, event := range events {
		if event.Type == protocol.EventDone {
			return true
		}
	}
	return false
}
