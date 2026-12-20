package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

func mcpToolResult(value any, failed bool) map[string]any {
	data, _ := json.Marshal(value)
	result := map[string]any{
		"content":           []map[string]string{{"type": "text", "text": string(data)}},
		"structuredContent": value,
	}
	if failed {
		result["isError"] = true
	}
	return result
}

func mcpToolError(err error) map[string]any {
	return mcpToolResult(map[string]any{"error": err.Error()}, true)
}

var errWidgetNotFound = errors.New("boksen findes ikke")

func findWidget(layout *Layout, id, widgetType string) (*Widget, error) {
	var found *Widget
	for index := range layout.Widgets {
		widget := &layout.Widgets[index]
		if widget.Type != widgetType || id != "" && widget.ID != id {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("flere %s-bokse findes; angiv widgetId", widgetType)
		}
		found = widget
	}
	if found == nil {
		if id != "" {
			return nil, fmt.Errorf("%w: ingen %s-boks med ID %q", errWidgetNotFound, widgetType, id)
		}
		return nil, fmt.Errorf("%w: ingen %s-boks", errWidgetNotFound, widgetType)
	}
	return found, nil
}

func savedLayoutResult(layout Layout, revision, message string) map[string]any {
	return mcpToolResult(map[string]any{"message": message, "layout": layout, "revision": revision}, false)
}

func newWidgetID(widgetType string) (string, error) {
	id, err := randomCode()
	return widgetType + "-" + id, err
}

func placeWidget(layout *Layout, candidate Widget) error {
	rows := []int{1, 2}
	if widgetTypes[candidate.Type].Header {
		rows = []int{0}
	}
	for _, y := range rows {
		for x := 0; x <= 12-candidate.W; x++ {
			candidate.X, candidate.Y = x, y
			trial := *layout
			trial.Widgets = append(append([]Widget(nil), layout.Widgets...), candidate)
			if trial.validate() == nil {
				*layout = trial
				return nil
			}
		}
	}
	return fmt.Errorf("der er ikke plads til en %s-boks; flyt eller fjern først en anden boks", candidate.Type)
}

func (e *editor) dashboardStatus() (map[string]any, error) {
	layout, currentRevision, err := e.layoutSnapshot()
	if err != nil {
		return nil, err
	}
	now := time.Now().In(e.location)
	track, musicStatus := e.spotify.snapshot()
	var musicTrack any
	if track != nil {
		musicTrack = map[string]any{"title": track.Title, "artist": track.Artist, "progressMs": track.ProgressMs, "durationMs": track.DurationMs}
	}
	events, calendarStatus := e.calendar.snapshot(now)
	weather := make([]map[string]any, 0)
	for _, widget := range layout.Widgets {
		if widget.Type != "weather" {
			continue
		}
		reading, status := e.weather.state(widget.Weather)
		weather = append(weather, map[string]any{"widgetId": widget.ID, "status": status, "reading": reading})
	}
	reading, systemStatus := e.system.snapshot()
	return map[string]any{
		"version": buildVersion, "layout": layout, "revision": currentRevision,
		"weather":  weather,
		"music":    map[string]any{"status": musicStatus, "track": musicTrack},
		"calendar": map[string]any{"status": calendarStatus, "events": events},
		"system":   map[string]any{"status": systemStatus, "reading": reading},
	}, nil
}

func (e *editor) showNote(arguments []byte) (map[string]any, error) {
	var input struct {
		WidgetID string   `json:"widgetId"`
		Title    string   `json:"title"`
		Lines    []string `json:"lines"`
		Accent   string   `json:"accent"`
	}
	if err := decodeMCPParams(arguments, &input); err != nil {
		return nil, err
	}
	if input.Lines == nil {
		return mcpToolError(errors.New("lines kræves; brug en tom liste for at rydde noten")), nil
	}
	layout, nextRevision, err := e.updateLayout(func(layout *Layout) error {
		widget, err := findWidget(layout, input.WidgetID, "note")
		if err != nil && (input.WidgetID != "" || !errors.Is(err, errWidgetNotFound)) {
			return err
		}
		if widget == nil {
			id, err := newWidgetID("note")
			if err != nil {
				return err
			}
			candidate := Widget{ID: id, Type: "note", W: 4, H: 1, Accent: input.Accent, Title: input.Title, Lines: input.Lines}
			if candidate.Accent == "" {
				candidate.Accent = "#93efbc"
			}
			if candidate.Title == "" {
				candidate.Title = "Noter"
			}
			return placeWidget(layout, candidate)
		}
		widget.Lines = input.Lines
		if input.Title != "" {
			widget.Title = input.Title
		}
		if input.Accent != "" {
			widget.Accent = input.Accent
		}
		return nil
	})
	if err != nil {
		return mcpToolError(err), nil
	}
	return savedLayoutResult(layout, nextRevision, "Noten er vist på TV’et"), nil
}

func (e *editor) addBox(arguments []byte) (map[string]any, error) {
	var input struct {
		ID      string           `json:"id"`
		Type    string           `json:"type"`
		X       *int             `json:"x"`
		Y       *int             `json:"y"`
		W       *int             `json:"w"`
		H       *int             `json:"h"`
		Accent  string           `json:"accent"`
		Title   string           `json:"title"`
		Lines   []string         `json:"lines"`
		Weather *WeatherLocation `json:"weather"`
	}
	if err := decodeMCPParams(arguments, &input); err != nil {
		return nil, err
	}
	if _, known := widgetTypes[input.Type]; input.Type == "clock" || !known {
		return mcpToolError(fmt.Errorf("ukendt eller ikke-tilladt bokstype %q", input.Type)), nil
	}
	layout, nextRevision, err := e.updateLayout(func(layout *Layout) error {
		id := input.ID
		if id == "" {
			var err error
			id, err = newWidgetID(input.Type)
			if err != nil {
				return err
			}
		}
		candidate := Widget{ID: id, Type: input.Type, W: widgetTypes[input.Type].Width, H: 1, Accent: input.Accent, Title: input.Title, Lines: input.Lines, Weather: input.Weather}
		if candidate.Accent == "" {
			candidate.Accent = "#93efbc"
		}
		boundsSet := input.X != nil || input.Y != nil || input.W != nil || input.H != nil
		if boundsSet {
			if input.X == nil || input.Y == nil || input.W == nil || input.H == nil {
				return errors.New("x, y, w og h skal alle angives, eller alle udelades for automatisk placering")
			}
			candidate.X, candidate.Y, candidate.W, candidate.H = *input.X, *input.Y, *input.W, *input.H
			trial := *layout
			trial.Widgets = append(append([]Widget(nil), layout.Widgets...), candidate)
			if err := trial.validate(); err != nil {
				return err
			}
			*layout = trial
			return nil
		}
		return placeWidget(layout, candidate)
	})
	if err != nil {
		return mcpToolError(err), nil
	}
	return savedLayoutResult(layout, nextRevision, "Den nye boks er tilføjet på TV’et"), nil
}

func (e *editor) updateBox(arguments []byte) (map[string]any, error) {
	var input struct {
		WidgetID string    `json:"widgetId"`
		Title    *string   `json:"title"`
		Lines    *[]string `json:"lines"`
		Accent   string    `json:"accent"`
	}
	if err := decodeMCPParams(arguments, &input); err != nil {
		return nil, err
	}
	if input.Title == nil && input.Lines == nil && input.Accent == "" {
		return mcpToolError(errors.New("angiv mindst ét af felterne title, lines eller accent")), nil
	}
	layout, nextRevision, err := e.updateLayout(func(layout *Layout) error {
		for index := range layout.Widgets {
			widget := &layout.Widgets[index]
			if widget.ID != input.WidgetID {
				continue
			}
			if widget.Type == "system" && input.Lines != nil {
				return errors.New("systemboksen bruger live målinger, ikke redigerbar tekst")
			}
			if input.Title != nil {
				widget.Title = *input.Title
			}
			if input.Lines != nil {
				widget.Lines = *input.Lines
			}
			if input.Accent != "" {
				widget.Accent = input.Accent
			}
			return nil
		}
		return fmt.Errorf("fandt ikke boksen %q", input.WidgetID)
	})
	if err != nil {
		return mcpToolError(err), nil
	}
	return savedLayoutResult(layout, nextRevision, "Boksen er opdateret på TV’et"), nil
}

func (e *editor) addTask(arguments []byte) (map[string]any, error) {
	var input struct {
		WidgetID string `json:"widgetId"`
		Text     string `json:"text"`
	}
	if err := decodeMCPParams(arguments, &input); err != nil {
		return nil, err
	}
	input.Text = strings.TrimSpace(input.Text)
	if input.Text == "" {
		return mcpToolError(errors.New("opgaveteksten må ikke være tom")), nil
	}
	layout, nextRevision, err := e.updateLayout(func(layout *Layout) error {
		widget, err := findWidget(layout, input.WidgetID, "tasks")
		if err != nil {
			return err
		}
		lines, _ := taskLines(*widget)
		if widget.Lines == nil {
			lines = []string{}
		}
		for _, line := range lines {
			if strings.EqualFold(line, input.Text) {
				return errors.New("opgaven findes allerede")
			}
		}
		if len(lines) >= 5 {
			return errors.New("opgaveboksen er fuld; fuldfør eller fjern først en opgave")
		}
		widget.Lines = append(lines, input.Text)
		return nil
	})
	if err != nil {
		return mcpToolError(err), nil
	}
	return savedLayoutResult(layout, nextRevision, "Opgaven er føjet til TV’et"), nil
}

func (e *editor) completeTask(arguments []byte) (map[string]any, error) {
	var input struct {
		WidgetID string `json:"widgetId"`
		Text     string `json:"text"`
	}
	if err := decodeMCPParams(arguments, &input); err != nil {
		return nil, err
	}
	input.Text = strings.TrimSpace(input.Text)
	layout, nextRevision, err := e.updateLayout(func(layout *Layout) error {
		widget, err := findWidget(layout, input.WidgetID, "tasks")
		if err != nil {
			return err
		}
		if widget.Lines == nil {
			return errors.New("boksen indeholder kun eksempelopgaver; tilføj først en rigtig opgave")
		}
		lines, _ := taskLines(*widget)
		for index, line := range lines {
			if strings.EqualFold(line, input.Text) {
				widget.Lines = append(append([]string{}, lines[:index]...), lines[index+1:]...)
				return nil
			}
		}
		return fmt.Errorf("fandt ikke opgaven %q", input.Text)
	})
	if err != nil {
		return mcpToolError(err), nil
	}
	return savedLayoutResult(layout, nextRevision, "Opgaven er fuldført og fjernet fra TV’et"), nil
}

func (e *editor) moveBox(arguments []byte) (map[string]any, error) {
	var input struct {
		WidgetID string `json:"widgetId"`
		X        *int   `json:"x"`
		Y        *int   `json:"y"`
		W        *int   `json:"w"`
		H        *int   `json:"h"`
	}
	if err := decodeMCPParams(arguments, &input); err != nil {
		return nil, err
	}
	if input.X == nil || input.Y == nil || input.W == nil || input.H == nil {
		return mcpToolError(errors.New("x, y, w og h er alle påkrævet")), nil
	}
	layout, nextRevision, err := e.updateLayout(func(layout *Layout) error {
		for index := range layout.Widgets {
			if layout.Widgets[index].ID == input.WidgetID {
				layout.Widgets[index].X, layout.Widgets[index].Y = *input.X, *input.Y
				layout.Widgets[index].W, layout.Widgets[index].H = *input.W, *input.H
				return nil
			}
		}
		return fmt.Errorf("fandt ikke boksen %q", input.WidgetID)
	})
	if err != nil {
		return mcpToolError(err), nil
	}
	return savedLayoutResult(layout, nextRevision, "Boksen er flyttet"), nil
}

func (e *editor) removeBox(arguments []byte) (map[string]any, error) {
	var input struct {
		WidgetID string `json:"widgetId"`
	}
	if err := decodeMCPParams(arguments, &input); err != nil {
		return nil, err
	}
	layout, nextRevision, err := e.updateLayout(func(layout *Layout) error {
		for index, widget := range layout.Widgets {
			if widget.ID == input.WidgetID {
				layout.Widgets = append(layout.Widgets[:index], layout.Widgets[index+1:]...)
				return nil
			}
		}
		return fmt.Errorf("fandt ikke boksen %q", input.WidgetID)
	})
	if err != nil {
		return mcpToolError(err), nil
	}
	return savedLayoutResult(layout, nextRevision, "Boksen er fjernet fra TV’et"), nil
}

func (e *editor) callDashboardTool(name string, arguments []byte) (map[string]any, error) {
	if name == "dashboard_status" {
		if err := decodeMCPParams(arguments, &struct{}{}); err != nil {
			return nil, err
		}
		status, err := e.dashboardStatus()
		if err != nil {
			return mcpToolError(err), nil
		}
		return mcpToolResult(status, false), nil
	}
	switch name {
	case "dashboard_add_box":
		return e.addBox(arguments)
	case "dashboard_update_box":
		return e.updateBox(arguments)
	case "dashboard_show_note":
		return e.showNote(arguments)
	case "dashboard_add_task":
		return e.addTask(arguments)
	case "dashboard_complete_task":
		return e.completeTask(arguments)
	case "dashboard_move_box":
		return e.moveBox(arguments)
	case "dashboard_remove_box":
		return e.removeBox(arguments)
	default:
		return nil, fmt.Errorf("ukendt værktøj %q", name)
	}
}
