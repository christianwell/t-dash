package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

type mcpTestReply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *mcpError       `json:"error"`
}

type mcpTestToolResult struct {
	StructuredContent struct {
		Layout   Layout `json:"layout"`
		Revision string `json:"revision"`
		Error    string `json:"error"`
	} `json:"structuredContent"`
	IsError bool `json:"isError"`
}

func newMCPTestEditor(t *testing.T) *editor {
	t.Helper()
	path := filepath.Join(t.TempDir(), "layout.json")
	if err := initializeConfig(path); err != nil {
		t.Fatal(err)
	}
	location, _ := time.LoadLocation("Europe/Copenhagen")
	e, err := newEditor(path, location, newWeatherService(path), newSpotifyService(path, ""), newCalendarService(path), newSystemService(), newUpdater(path, ""))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.close)
	return e
}

func mcpTestRequest(t *testing.T, e *editor, method string, params any) (*httptest.ResponseRecorder, mcpTestReply) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/mcp", bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	response := httptest.NewRecorder()
	e.ServeHTTP(response, req)
	var reply mcpTestReply
	if response.Code == http.StatusOK {
		if err := json.Unmarshal(response.Body.Bytes(), &reply); err != nil {
			t.Fatalf("invalid MCP response: %v: %s", err, response.Body.String())
		}
	}
	return response, reply
}

func callMCPTestTool(t *testing.T, e *editor, name string, arguments any) mcpTestToolResult {
	t.Helper()
	response, reply := mcpTestRequest(t, e, "tools/call", map[string]any{"name": name, "arguments": arguments})
	if response.Code != http.StatusOK || reply.Error != nil {
		t.Fatalf("tool call %s failed: HTTP %d, RPC %+v", name, response.Code, reply.Error)
	}
	var result mcpTestToolResult
	if err := json.Unmarshal(reply.Result, &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestMCPInitializeAndDiscoverTools(t *testing.T) {
	e := newMCPTestEditor(t)
	response, reply := mcpTestRequest(t, e, "initialize", map[string]any{
		"protocolVersion": "2025-06-18", "capabilities": map[string]any{"elicitation": map[string]any{}},
		"clientInfo": map[string]any{"name": "test-client", "version": "1.0"}, "_meta": map[string]any{"test": true},
	})
	if response.Code != http.StatusOK || reply.Error != nil {
		t.Fatalf("initialize failed: %d %s", response.Code, response.Body.String())
	}
	var initialized struct {
		ProtocolVersion string `json:"protocolVersion"`
		ServerInfo      struct {
			Name string `json:"name"`
		} `json:"serverInfo"`
	}
	if err := json.Unmarshal(reply.Result, &initialized); err != nil {
		t.Fatal(err)
	}
	if initialized.ProtocolVersion != "2025-06-18" || initialized.ServerInfo.Name != "dashboardos" {
		t.Fatalf("unexpected initialize result: %+v", initialized)
	}
	_, toolsReply := mcpTestRequest(t, e, "tools/list", map[string]any{})
	var tools struct {
		Tools []struct {
			Name        string `json:"name"`
			Annotations struct {
				ReadOnly bool `json:"readOnlyHint"`
			} `json:"annotations"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(toolsReply.Result, &tools); err != nil {
		t.Fatal(err)
	}
	if len(tools.Tools) != 8 || tools.Tools[0].Name != "dashboard_status" || !tools.Tools[0].Annotations.ReadOnly {
		t.Fatalf("unexpected tools: %+v", tools.Tools)
	}
}

func TestMCPToolsPersistNotesTasksAndLayout(t *testing.T) {
	e := newMCPTestEditor(t)
	initial := callMCPTestTool(t, e, "dashboard_status", map[string]any{})
	if initial.IsError || initial.StructuredContent.Revision == "" {
		t.Fatalf("status failed: %+v", initial)
	}

	added := callMCPTestTool(t, e, "dashboard_add_task", map[string]any{"text": "Køb mælk"})
	if added.IsError {
		t.Fatal(added.StructuredContent.Error)
	}
	tasks, err := findWidget(&added.StructuredContent.Layout, "tasks", "tasks")
	if err != nil || len(tasks.Lines) != 1 || tasks.Lines[0] != "Køb mælk" {
		t.Fatalf("first real task did not replace demo tasks: %+v, %v", tasks, err)
	}
	if duplicate := callMCPTestTool(t, e, "dashboard_add_task", map[string]any{"text": "køb mælk"}); !duplicate.IsError {
		t.Fatal("duplicate task was accepted")
	}
	if second := callMCPTestTool(t, e, "dashboard_add_task", map[string]any{"text": "Skriv dagens plan"}); second.IsError {
		t.Fatal(second.StructuredContent.Error)
	}
	completed := callMCPTestTool(t, e, "dashboard_complete_task", map[string]any{"text": "køb mælk"})
	tasks, err = findWidget(&completed.StructuredContent.Layout, "tasks", "tasks")
	if completed.IsError || err != nil || len(tasks.Lines) != 1 || tasks.Lines[0] != "Skriv dagens plan" {
		t.Fatalf("task completion failed: %+v, %v", completed, err)
	}

	if full := callMCPTestTool(t, e, "dashboard_show_note", map[string]any{"title": "Dagens plan", "lines": []string{"Morgenmad", "Skole", "Læs 20 minutter"}}); !full.IsError {
		t.Fatal("note was added without free grid space")
	}
	if removed := callMCPTestTool(t, e, "dashboard_remove_box", map[string]any{"widgetId": "spending"}); removed.IsError {
		t.Fatal(removed.StructuredContent.Error)
	}
	note := callMCPTestTool(t, e, "dashboard_show_note", map[string]any{"title": "Dagens plan", "lines": []string{"Morgenmad", "Skole", "Læs 20 minutter"}})
	if note.IsError {
		t.Fatal(note.StructuredContent.Error)
	}
	noteWidget, err := findWidget(&note.StructuredContent.Layout, "", "note")
	if err != nil || noteWidget.X != 8 || noteWidget.Y != 2 || noteWidget.Title != "Dagens plan" {
		t.Fatalf("note was not placed in free space: %+v, %v", noteWidget, err)
	}
	updated := callMCPTestTool(t, e, "dashboard_show_note", map[string]any{"lines": []string{"Opdateret plan"}})
	if updated.IsError || len(updated.StructuredContent.Layout.Widgets) != len(note.StructuredContent.Layout.Widgets) {
		t.Fatalf("note update added another box or failed: %+v", updated)
	}
	beforeInvalidMove := updated.StructuredContent.Revision
	invalid := callMCPTestTool(t, e, "dashboard_move_box", map[string]any{"widgetId": noteWidget.ID, "x": 8, "y": 0, "w": 4, "h": 1})
	if !invalid.IsError {
		t.Fatal("note was allowed in the weather header")
	}
	current, currentRevision, err := e.layoutSnapshot()
	if err != nil || currentRevision != beforeInvalidMove {
		t.Fatal("invalid MCP move changed the saved layout")
	}
	if err := current.validate(); err != nil {
		t.Fatal(err)
	}
	if removed := callMCPTestTool(t, e, "dashboard_remove_box", map[string]any{"widgetId": "clock"}); !removed.IsError {
		t.Fatal("required clock was removed")
	}
	if _, err := e.replaceLayout(initial.StructuredContent.Layout, initial.StructuredContent.Revision); !errors.Is(err, errLayoutConflict) {
		t.Fatalf("stale editor revision was accepted: %v", err)
	}
	if removed := callMCPTestTool(t, e, "dashboard_remove_box", map[string]any{"widgetId": "music"}); removed.IsError {
		t.Fatal(removed.StructuredContent.Error)
	}
	custom := callMCPTestTool(t, e, "dashboard_add_box", map[string]any{"id": "family-board", "type": "activity", "title": "Familien", "lines": []string{"Husk madpakke"}, "accent": "#8da6f4"})
	customWidget, err := findWidget(&custom.StructuredContent.Layout, "family-board", "activity")
	if custom.IsError || err != nil || customWidget.X != 0 || customWidget.Y != 2 {
		t.Fatalf("custom box was not created automatically: %+v, %v", custom, err)
	}
	changed := callMCPTestTool(t, e, "dashboard_update_box", map[string]any{"widgetId": "family-board", "title": "Familiens uge", "lines": []string{"Mandag · sport", "Torsdag · fri"}, "accent": "#e3a986"})
	customWidget, err = findWidget(&changed.StructuredContent.Layout, "family-board", "activity")
	if changed.IsError || err != nil || customWidget.Title != "Familiens uge" || len(customWidget.Lines) != 2 || customWidget.Accent != "#e3a986" {
		t.Fatalf("custom box was not updated: %+v, %v", changed, err)
	}
	if duplicate := callMCPTestTool(t, e, "dashboard_add_box", map[string]any{"id": "family-board", "type": "note"}); !duplicate.IsError {
		t.Fatal("duplicate custom box ID was accepted")
	}
	if invalidType := callMCPTestTool(t, e, "dashboard_add_box", map[string]any{"type": "shell"}); !invalidType.IsError {
		t.Fatal("arbitrary shell box type was accepted")
	}
	current = changed.StructuredContent.Layout
	if saved, err := loadLayout(e.path); err != nil || len(saved.Widgets) != len(current.Widgets) {
		t.Fatalf("MCP layout did not survive readback: %+v, %v", saved, err)
	}
}

func TestMCPRejectsNonlocalAndInvalidRequests(t *testing.T) {
	e := newMCPTestEditor(t)
	body := []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	request := func(remote, host, origin string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://"+host+"/mcp", bytes.NewReader(body))
		req.RemoteAddr = remote
		req.Host = host
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		response := httptest.NewRecorder()
		e.ServeHTTP(response, req)
		return response
	}
	if got := request("192.0.2.10:1234", "127.0.0.1:8080", "").Code; got != http.StatusNotFound {
		t.Fatalf("LAN MCP request: %d", got)
	}
	if got := request("127.0.0.1:1234", "attacker.local", "").Code; got != http.StatusNotFound {
		t.Fatalf("DNS rebinding request: %d", got)
	}
	if got := request("127.0.0.1:1234", "127.0.0.1:8080", "http://attacker.local").Code; got != http.StatusForbidden {
		t.Fatalf("cross-origin MCP request: %d", got)
	}
	if got := request("127.0.0.1:1234", "127.0.0.1:8080", "http://127.0.0.1:8080").Code; got != http.StatusOK {
		t.Fatalf("same-origin local MCP request: %d", got)
	}
	response, _ := mcpTestRequest(t, e, "ping", map[string]any{})
	if response.Code != http.StatusOK {
		t.Fatalf("ping: %d", response.Code)
	}
}
