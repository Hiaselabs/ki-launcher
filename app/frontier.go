package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"
)

// frontierURL: FrontierWatch veröffentlicht dort, welche KI-Modelle es gibt. Im Test ersetzt.
var frontierURL = "https://raw.githubusercontent.com/Hiaselabs/frontierwatch/main/modelle.json"

type FrontierModel struct {
	Name    string  `json:"name"`
	Firma   string  `json:"firma"`
	Datum   string  `json:"datum"`
	Offen   string  `json:"offen"` // ja, nein, angekündigt
	Score   float64 `json:"score,omitempty"`
	IndexV5 float64 `json:"index_v5,omitempty"`
	GB4bit  float64 `json:"gb_4bit,omitempty"`
	Geraet  string  `json:"geraet,omitempty"` // lap, pc, ws, mac, srv
	Param   string  `json:"parameter,omitempty"`
}

type FrontierData struct {
	Stand   string          `json:"stand"`
	Modelle []FrontierModel `json:"modelle"`
}

// FrontierSvc hält den letzten Stand von FrontierWatch, auch über einen Neustart ohne Internet.
type FrontierSvc struct {
	mu      sync.Mutex
	data    FrontierData
	checked time.Time
	err     string
	cache   string
}

var dayRe = regexp.MustCompile(`^\d{4}-\d\d-\d\d$`)

func parseFrontier(b []byte) (FrontierData, error) {
	var d FrontierData
	if err := json.Unmarshal(b, &d); err != nil {
		return d, err
	}
	if !dayRe.MatchString(d.Stand) || len(d.Modelle) < 5 {
		return d, errors.New("FrontierWatch: unerwarteter Inhalt")
	}
	return d, nil
}

func NewFrontier(dataDir string) *FrontierSvc {
	f := &FrontierSvc{cache: filepath.Join(dataDir, "frontier-cache.json")}
	if b, err := os.ReadFile(f.cache); err == nil {
		if d, err := parseFrontier(b); err == nil {
			f.data = d
			if fi, err := os.Stat(f.cache); err == nil {
				f.checked = fi.ModTime()
			}
		}
	}
	return f
}

func (f *FrontierSvc) Refresh() {
	b, err := func() ([]byte, error) {
		req, _ := http.NewRequest("GET", frontierURL, nil)
		req.Header.Set("User-Agent", "KI-Zentrale/"+version)
		resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
		if err != nil {
			return nil, errors.New("GitHub nicht erreichbar")
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return nil, errors.New("GitHub antwortet mit " + resp.Status)
		}
		return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	}()
	var d FrontierData
	if err == nil {
		d, err = parseFrontier(b)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err != nil {
		f.err = err.Error()
		logf("Listen", "warn", "FrontierWatch: %s", f.err)
		return
	}
	f.data, f.checked, f.err = d, time.Now(), ""
	os.WriteFile(f.cache, b, 0o644)
	logf("Listen", "ok", "FrontierWatch geprüft, Stand %s", d.Stand)
}

func (f *FrontierSvc) JSON() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	m := map[string]any{"stand": f.data.Stand, "modelle": f.data.Modelle, "error": f.err}
	if !f.checked.IsZero() {
		m["checked"] = f.checked.UTC().Format(time.RFC3339)
	}
	return m
}
