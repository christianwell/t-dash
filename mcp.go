package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
)

const mcpProtocolVersion = "2025-11-25"

var supportedMCPVersions = map[string]bool{
	"2025-03-26": true,
	"2025-06-18": true,
	"2025-11-25": true,
}

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpError       `json:"error,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func loopbackHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	host = strings.Trim(host, "[]")
	return strings.EqualFold(host, "localhost") || net.ParseIP(host) != nil && net.ParseIP(host).IsLoopback()
}

func localMCPRequest(r *http.Request) bool {
	remote, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !net.ParseIP(remote).IsLoopback() || !loopbackHost(r.Host) {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		parsed, err := url.Parse(origin)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || !strings.EqualFold(parsed.Host, r.Host) || parsed.User != nil || parsed.Path != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
			return false
		}
	}
	return true
}

func writeMCPError(w http.ResponseWriter, status int, id json.RawMessage, code int, message string) {
	if id == nil {
		id = json.RawMessage("null")
	}
	writeJSON(w, status, mcpResponse{JSONRPC: "2.0", ID: id, Error: &mcpError{Code: code, Message: message}})
}

func (e *editor) serveMCP(w http.ResponseWriter, r *http.Request) {
	if e.oauth == nil && !localMCPRequest(r) {
		if r.Header.Get("Origin") != "" && loopbackHost(r.Host) {
			apiError(w, http.StatusForbidden, "MCP accepterer kun lokale anmodninger med samme oprindelse")
			return
		}
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		apiError(w, http.StatusMethodNotAllowed, "MCP bruger POST; en separat SSE-strøm tilbydes ikke")
		return
	}
	accept := strings.ToLower(r.Header.Get("Accept"))
	if !strings.Contains(accept, "application/json") || !strings.Contains(accept, "text/event-stream") {
		writeMCPError(w, http.StatusNotAcceptable, nil, -32600, "Accept skal indeholde application/json og text/event-stream")
		return
	}
	if version := r.Header.Get("MCP-Protocol-Version"); version != "" && !supportedMCPVersions[version] {
		writeMCPError(w, http.StatusBadRequest, nil, -32602, "MCP-protokolversion understøttes ikke; brug "+mcpProtocolVersion)
		return
	}
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		writeMCPError(w, http.StatusUnsupportedMediaType, nil, -32600, "Content-Type skal være application/json")
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 65537))
	if err != nil {
		writeMCPError(w, http.StatusBadRequest, nil, -32700, "Kunne ikke læse JSON-RPC-anmodningen")
		return
	}
	if len(data) > 65536 {
		writeMCPError(w, http.StatusRequestEntityTooLarge, nil, -32600, "MCP-anmodningen er for stor")
		return
	}
	var request mcpRequest
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		writeMCPError(w, http.StatusBadRequest, nil, -32700, "Ugyldig JSON")
		return
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		writeMCPError(w, http.StatusBadRequest, nil, -32600, "Kun én JSON-RPC-besked er tilladt")
		return
	}
	if request.JSONRPC != "2.0" || request.Method == "" {
		writeMCPError(w, http.StatusBadRequest, request.ID, -32600, "Ugyldig JSON-RPC 2.0-anmodning")
		return
	}
	if request.ID == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	response := mcpResponse{JSONRPC: "2.0", ID: request.ID}
	switch request.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string          `json:"protocolVersion"`
			Capabilities    json.RawMessage `json:"capabilities"`
			ClientInfo      json.RawMessage `json:"clientInfo"`
			Meta            json.RawMessage `json:"_meta"`
		}
		if len(request.Params) > 0 {
			if err := decodeMCPParams(request.Params, &params); err != nil {
				response.Error = &mcpError{Code: -32602, Message: err.Error()}
				break
			}
		}
		version := params.ProtocolVersion
		if !supportedMCPVersions[version] {
			version = mcpProtocolVersion
		}
		response.Result = map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]string{"name": "dashboardos", "title": "DashboardOS", "version": buildVersion},
			"instructions":    "Manage the user's DashboardOS TV. Use dashboard_status for the saved layout and live states. Create and edit boxes with dashboard_add_box and dashboard_update_box. Show short plans with dashboard_show_note and manage real tasks with the task tools. A successful write changes the TV within about one second. Never claim an unconfirmed write succeeded. Credentials and private integration URLs are not exposed.",
		}
	case "ping":
		response.Result = map[string]any{}
	case "tools/list":
		response.Result = map[string]any{"tools": dashboardTools()}
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments,omitempty"`
			Meta      json.RawMessage `json:"_meta"`
		}
		if err := decodeMCPParams(request.Params, &params); err != nil || params.Name == "" {
			response.Error = &mcpError{Code: -32602, Message: "tools/call kræver et værktøjsnavn og gyldige argumenter"}
			break
		}
		result, err := e.callDashboardTool(params.Name, params.Arguments)
		if err != nil {
			response.Error = &mcpError{Code: -32602, Message: err.Error()}
		} else {
			response.Result = result
		}
	default:
		response.Error = &mcpError{Code: -32601, Message: "Metoden findes ikke"}
	}
	writeJSON(w, http.StatusOK, response)
}

func decodeMCPParams(data []byte, target any) error {
	if len(data) == 0 {
		data = []byte("{}")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("ekstra JSON i parametre")
	}
	return nil
}

func toolSchema(properties map[string]any, required ...string) map[string]any {
	schema := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func dashboardTools() []map[string]any {
	var types []string
	for name := range widgetTypes {
		if name != "clock" {
			types = append(types, name)
		}
	}
	sort.Strings(types)
	id := map[string]any{"type": "string", "description": "Widget ID from dashboard_status"}
	widgetID := map[string]any{"type": "string", "description": "Optional widget ID when more than one box of this type exists"}
	text := map[string]any{"type": "string", "minLength": 1, "maxLength": 80}
	tools := []map[string]any{
		{
			"name": "dashboard_status", "title": "Read dashboard",
			"description": "Use this to read the current boxes, notes and tasks plus live weather, music, calendar and Raspberry Pi health. It never returns credentials, tokens or calendar URLs.",
			"inputSchema": toolSchema(map[string]any{}),
			"annotations": map[string]any{"readOnlyHint": true, "destructiveHint": false, "openWorldHint": false},
		},
		{
			"name": "dashboard_add_box", "title": "Create a dashboard box",
			"description": "Create a dashboard box. Omit all bounds for automatic placement or provide x, y, w and h together. For countdown use lines[0] as YYYY-MM-DD; for worldclock use an IANA zone. Rain and sunlight use the weather box location. Start focus from the editor.",
			"inputSchema": toolSchema(map[string]any{
				"id":    map[string]any{"type": "string", "pattern": "^[A-Za-z0-9][A-Za-z0-9_-]*$", "description": "Optional stable unique ID; generated when omitted"},
				"type":  map[string]any{"type": "string", "enum": types},
				"title": map[string]any{"type": "string", "maxLength": 48}, "lines": map[string]any{"type": "array", "maxItems": 5, "items": text},
				"accent": map[string]any{"type": "string", "pattern": "^#[0-9a-fA-F]{6}$", "default": "#93efbc"},
				"x":      map[string]any{"type": "integer", "minimum": 0, "maximum": 11}, "y": map[string]any{"type": "integer", "minimum": 0, "maximum": 2},
				"w": map[string]any{"type": "integer", "minimum": 4, "maximum": 12}, "h": map[string]any{"type": "integer", "minimum": 1, "maximum": 2},
				"weather": map[string]any{"type": "object", "additionalProperties": false, "required": []string{"name", "latitude", "longitude"}, "properties": map[string]any{
					"name": map[string]any{"type": "string", "maxLength": 80}, "latitude": map[string]any{"type": "number", "minimum": -90, "maximum": 90}, "longitude": map[string]any{"type": "number", "minimum": -180, "maximum": 180},
				}},
			}, "type"),
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false, "openWorldHint": false},
		},
		{
			"name": "dashboard_update_box", "title": "Edit box content and style",
			"description": "Use this to change any existing box title, text lines or accent color. Empty title or lines clear those fields. System text stays live and cannot be replaced. Use dashboard_move_box for position and size.",
			"inputSchema": toolSchema(map[string]any{
				"widgetId": id, "title": map[string]any{"type": "string", "maxLength": 48},
				"lines":  map[string]any{"type": "array", "maxItems": 5, "items": text},
				"accent": map[string]any{"type": "string", "pattern": "^#[0-9a-fA-F]{6}$"},
			}, "widgetId"),
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false, "openWorldHint": false},
		},
		{
			"name": "dashboard_show_note", "title": "Show a note on TV",
			"description": "Use this to bring a short plan, reminder, shopping list or other answer onto the TV. It updates an existing Notes box or adds one in the first free 4-column space. Pass an empty lines array to clear it.",
			"inputSchema": toolSchema(map[string]any{
				"widgetId": widgetID, "title": map[string]any{"type": "string", "maxLength": 48, "default": "Noter"},
				"lines":  map[string]any{"type": "array", "maxItems": 5, "items": text},
				"accent": map[string]any{"type": "string", "pattern": "^#[0-9a-fA-F]{6}$", "default": "#93efbc"},
			}, "lines"),
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false, "openWorldHint": false},
		},
		{
			"name": "dashboard_add_task", "title": "Add a task",
			"description": "Use this to add a real task to a Tasks box. The first added task replaces the sample tasks. At most five visible tasks fit in one box.",
			"inputSchema": toolSchema(map[string]any{"widgetId": widgetID, "text": text}, "text"),
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false, "openWorldHint": false},
		},
		{
			"name": "dashboard_complete_task", "title": "Complete a task",
			"description": "Use this when the user says a task is done. It removes the matching task text from the TV. Read dashboard_status first when the exact text is unclear.",
			"inputSchema": toolSchema(map[string]any{"widgetId": widgetID, "text": text}, "text"),
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": true, "openWorldHint": false},
		},
		{
			"name": "dashboard_move_box", "title": "Move or resize a box",
			"description": "Use this to place a box on the 12-column by 3-row grid. Clock and weather belong in row zero; other boxes belong in rows one or two. All bounds are required and overlap is rejected.",
			"inputSchema": toolSchema(map[string]any{
				"widgetId": id,
				"x":        map[string]any{"type": "integer", "minimum": 0, "maximum": 11}, "y": map[string]any{"type": "integer", "minimum": 0, "maximum": 2},
				"w": map[string]any{"type": "integer", "minimum": 4, "maximum": 12}, "h": map[string]any{"type": "integer", "minimum": 1, "maximum": 2},
			}, "widgetId", "x", "y", "w", "h"),
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": false, "openWorldHint": false},
		},
		{
			"name": "dashboard_remove_box", "title": "Remove a box",
			"description": "Use this only when the user asks to remove a box from the TV. The required clock cannot be removed.",
			"inputSchema": toolSchema(map[string]any{"widgetId": id}, "widgetId"),
			"annotations": map[string]any{"readOnlyHint": false, "destructiveHint": true, "openWorldHint": false},
		},
	}
	for _, tool := range tools {
		tool["_meta"] = map[string]any{"securitySchemes": []map[string]any{{"type": "oauth2", "scopes": []string{oauthScope}}}}
	}
	return tools
}
