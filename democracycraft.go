package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

var dcWorlds = [...]string{"Reveille", "Hamilton", "Wilderness"}

type dcEvent struct {
	Region string    `json:"worldGuardRegionId"`
	Kind   string    `json:"eventType"`
	At     time.Time `json:"eventTime"`
	Price  *float64  `json:"price,omitempty"`
}

type dcReading struct {
	Updated time.Time
	Counts  [3]int
	Events  []dcEvent
}

type dcFeed struct {
	data         dcReading
	next         time.Time
	busy, failed bool
}

type dcService struct {
	ctx    context.Context
	client *http.Client
	path   string
	mu     sync.Mutex
	feeds  map[string]*dcFeed
}

func newDCService(path string) *dcService {
	s := &dcService{path: path + ".dc-", client: integrationHTTPClient(), feeds: map[string]*dcFeed{"dcmap": {}, "dcrealty": {}}}
	for key, f := range s.feeds {
		var cached dcReading
		if data, err := os.ReadFile(s.path + key + ".json"); err == nil && len(data) <= 16384 && json.Unmarshal(data, &cached) == nil {
			f.data = cached
		}
	}
	return s
}

// Only request feeds in use. Previews and the TV share one in-flight refresh per feed.
func (s *dcService) snapshot(key string, now time.Time) (dcReading, string) {
	if s == nil {
		return dcReading{}, "OFFLINE"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.feeds[key]
	if s.ctx != nil && !f.busy && !now.Before(f.next) {
		f.busy = true
		go s.refresh(key)
	}
	if f.data.Updated.IsZero() {
		if f.busy {
			return f.data, "HENTER"
		}
		return f.data, "OFFLINE"
	}
	if f.failed || f.next.IsZero() || now.Sub(f.data.Updated) > 2*time.Minute {
		return f.data, "FORÆLDET"
	}
	return f.data, "LIVE"
}

func (s *dcService) refresh(key string) {
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	var data dcReading
	ok := true
	if key == "dcmap" {
		for i, world := range dcWorlds {
			var result struct{ Players []struct{} }
			if !s.read(ctx, "https://map.democracycraft.net/maps/"+strings.ToLower(world)+"/live/players.json", &result) || result.Players == nil {
				ok = false
				break
			}
			data.Counts[i] = len(result.Players)
		}
	} else {
		ok = s.read(ctx, "https://realty.democracycraft.net/v1/activity?page=1&pageSize=5", &data) && data.Events != nil && len(data.Events) <= 5
		for i, e := range data.Events {
			data.Events[i].Region = integrationText(e.Region, 48)
			data.Events[i].Kind = integrationText(e.Kind, 24)
			if data.Events[i].Region == "" || data.Events[i].Kind == "" || e.At.IsZero() {
				ok = false
				break
			}
		}
	}
	if ok {
		data.Updated = time.Now()
		raw, _ := json.Marshal(data)
		_ = atomicFile(s.path+key+".json", raw)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.feeds[key]
	f.busy, f.failed, f.next = false, !ok, time.Now().Add(time.Minute)
	if ok {
		f.data = data
	}
}

func (s *dcService) read(ctx context.Context, url string, out any) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	res, err := s.client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return false
	}
	const limit = 256 * 1024
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	return err == nil && len(body) <= limit && json.Unmarshal(body, out) == nil
}

func (p *painter) dcCard(r image.Rectangle, now time.Time, w Widget, accent color.RGBA, s *dcService) {
	data, status := s.snapshot(w.Type, now)
	p.rounded(r, 20, card)
	x, y, width := r.Min.X+30, r.Min.Y, r.Dx()-60
	compact := r.Dy() <= 200
	title := w.Title
	if title == "" {
		title = widgetTypes[w.Type].Name
	}
	p.text(x, y+40, 23, false, strings.ToUpper(title), accent, width-140)
	p.text(x+width-120, y+40, 20, true, status, muted, 120)
	if data.Updated.IsZero() {
		text := "Ingen forbindelse"
		if status == "HENTER" {
			text = "Henter data…"
		}
		p.text(x, y+105, 34, true, text, white, width)
		return
	}
	if w.Type == "dcmap" {
		a, b, c := data.Counts[0], data.Counts[1], data.Counts[2]
		total := a + b + c
		if compact {
			p.text(x, y+93, 38, true, fmt.Sprintf("%d på kortet", total), white, width)
			p.text(x, y+137, 23, false, fmt.Sprintf("Reveille %d   ·   Hamilton %d   ·   Wilderness %d", a, b, c), muted, width)
			return
		}
		p.text(x, y+130, 72, true, strconv.Itoa(total), white, width)
		p.text(x, y+169, 26, false, "Spillere på kortet · kl. "+data.Updated.In(now.Location()).Format("15:04"), muted, width)
		for i, n := range data.Counts {
			base := y + 221 + i*48
			p.text(x, base, 23, false, dcWorlds[i], white, 141)
			bar := image.Rect(x+152, base-14, x+width-68, base-4)
			p.rounded(bar, 5, background)
			if n > 0 {
				bar.Max.X = bar.Min.X + max(4, bar.Dx()*n/total)
				p.rounded(bar, 2, accent)
			}
			p.text(x+width-54, base, 23, true, strconv.Itoa(n), white, 54)
		}
		return
	}
	if len(data.Events) == 0 {
		p.text(x, y+100, 29, false, "Ingen aktivitet", muted, width)
		return
	}
	n, size, step := 5, 26, 54
	if compact {
		n, size, step = 2, 23, 44
	}
	for i, e := range data.Events[:min(n, len(data.Events))] {
		base := y + 91 + i*step
		when := e.At.In(now.Location())
		stamp := when.Format("15:04")
		if when.YearDay() != now.YearDay() || when.Year() != now.Year() {
			stamp = when.Format("02/01")
		}
		kind := map[string]string{"RENT": "Leje", "SALE": "Salg", "SELL": "Salg", "EXPIRE": "Udløb", "BUY": "Køb", "RENEW": "Fornyet"}[e.Kind]
		if kind == "" {
			kind = strings.ReplaceAll(e.Kind, "_", " ")
		}
		p.text(x, base, 23, false, stamp, muted, 76)
		limit := width - 90
		if e.Price != nil {
			limit -= 130
			price := strings.Replace(strconv.FormatFloat(*e.Price, 'f', -1, 64), ".", ",", 1)
			p.text(x+width-120, base, 23, true, "$"+price, accent, 120)
		}
		p.text(x+85, base, size, false, kind+" · "+e.Region, white, limit)
	}
}
