package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// LastStart hält fest, wie weit der letzte Modellstart kam. Steht nach einem Programmstart noch
// „loading“ darin, ist die App dabei abgestürzt oder vom System beendet worden.
type LastStart struct {
	Label   string   `json:"label"`
	Repo    string   `json:"repo"`
	Tag     string   `json:"tag"`
	ModelID string   `json:"modelId"`
	Phase   string   `json:"phase"`
	At      string   `json:"at"`
	Error   string   `json:"error,omitempty"`
	Exit    string   `json:"exit,omitempty"`
	Crashed bool     `json:"crashed"`
	Log     []string `json:"log,omitempty"`
}

func (a *App) lastPath() string { return filepath.Join(a.dataDir, "letzter-start.json") }

// remember schreibt den Stand des laufenden Starts auf die Platte.
func (s *Server) remember(phase, msg string) {
	s.mu.Lock()
	if s.req.Repo == "" {
		s.mu.Unlock()
		return
	}
	req := s.req
	l := LastStart{Label: req.Label, Repo: req.Repo, Tag: req.Tag, ModelID: req.ModelID, Phase: phase, At: time.Now().Format(time.RFC3339), Error: msg, Exit: s.exit}
	if n := len(s.log); n > 0 {
		l.Log = append([]string{}, s.log[max(0, n-12):]...)
	}
	s.mu.Unlock()
	b, _ := json.MarshalIndent(l, "", " ")
	os.WriteFile(s.a.lastPath(), b, 0o600)
	switch {
	case phase == "ready":
		s.a.setFailed(req.key(), "")
	case phase == "error" && strings.Contains(l.Exit, "killed"):
		s.a.setFailed(req.key(), "Zu wenig Arbeitsspeicher")
	}
}

func (a *App) setFailed(key, why string) {
	if why == "" && a.state.Get().Failed[key] == "" {
		return
	}
	a.state.Update(func(st *State) {
		m := map[string]string{}
		for k, v := range st.Failed {
			m[k] = v
		}
		if why == "" {
			delete(m, key)
		} else {
			m[key] = why
		}
		st.Failed = m
	})
}

// checkLastStart liest beim Programmstart, ob der letzte Modellstart mitten drin abgerissen ist.
func (a *App) checkLastStart() {
	for k, v := range a.state.Get().Failed {
		if v == "App beim Laden abgestürzt" { // Einträge aus 1.3.22, oft nur ein abgebrochener Download
			a.setFailed(k, "")
		}
	}
	b, err := os.ReadFile(a.lastPath())
	if err != nil {
		return
	}
	var l LastStart
	if json.Unmarshal(b, &l) != nil || l.Repo == "" {
		return
	}
	l.Crashed = false
	// Bis 1.3.22 hieß auch ein laufender Download „loading“. Als Absturz zählt nur, wenn llama.cpp wirklich lud.
	if l.Phase == "loading" && loadRe.MatchString(strings.Join(l.Log, "\n")) {
		l.Crashed = true
		a.setFailed(StartReq{Repo: l.Repo, Tag: l.Tag}.key(), "Beim Laden in den RAM abgestürzt")
		l.Phase = "crashed"
		if nb, err := json.MarshalIndent(l, "", " "); err == nil {
			os.WriteFile(a.lastPath(), nb, 0o600)
		}
	}
	a.last = &l
}

// fastCores zählt die Kerne ohne die Stromsparkerne. Mit denen wird llama.cpp auf Handys langsamer.
func fastCores(freqs []float64) int {
	top := 0.0
	for _, f := range freqs {
		top = max(top, f)
	}
	n := 0
	for _, f := range freqs {
		if f >= top*0.72 {
			n++
		}
	}
	if n < 2 && len(freqs) > 2 {
		return len(freqs) / 2
	}
	return n
}

// tuneArgs passt llama-server an das Gerät an.
func tuneArgs(goos string, hw HW, req StartReq) []string {
	if goos == "android" {
		// Ein Gespräch gleichzeitig und kein Zwischenspeicher: ab Werk dürfte er bis 8 GB wachsen.
		a := []string{"--parallel", "1", "--cache-ram", "0"}
		if hw.CPU.Fast > 0 {
			a = append(a, "--threads", fmt.Sprint(hw.CPU.Fast))
		}
		if req.Tight {
			a = append(a, "--no-repack")
		}
		return a
	}
	if mb := int(hw.RAM.TotalGB * 1024 / 10); mb > 0 && mb < 8192 {
		return []string{"--cache-ram", fmt.Sprint(mb)}
	}
	return nil
}

func hideKey(args []string) []string {
	out := append([]string{}, args...)
	for i, v := range out {
		if v == "--api-key" && i+1 < len(out) {
			out[i+1] = "…"
		}
	}
	return out
}

// isLocal sagt, ob das Modell in dieser Variante komplett auf der Platte liegt.
func isLocal(dir, repo, tag string, vision bool) bool {
	for _, m := range localModels(dir) {
		if !repoMatchesKey(repo, m.Key) || m.Partial {
			continue
		}
		have, proj := false, false
		for _, f := range m.Files {
			l := strings.ToLower(f)
			if strings.Contains(l, "mmproj") {
				proj = true
			} else if tag == "" || strings.Contains(l, strings.ToLower(tag)) {
				have = true
			}
		}
		return have && (proj || !vision)
	}
	return false
}

var visRe = regexp.MustCompile(`"vision"\s*:\s*true|"modalities"\s*:\s*\[[^\]]*"(?:vision|image)"`)

// hasVision fragt das laufende Modell, ob es Bilder versteht.
func (s *Server) hasVision(port int) bool {
	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/props", port), nil)
	req.Header.Set("Authorization", "Bearer "+s.key)
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return visRe.Match(b)
}

// measuredRecently: Dasselbe Modell auf derselben Hardware nicht bei jedem Start neu messen.
func (a *App) measuredRecently(req StartReq) bool {
	for _, c := range a.state.Get().Calib {
		if c["hw"] == req.HW && c["model"] == req.ModelID && c["tag"] == req.Tag {
			if t, err := time.Parse(time.RFC3339, fmt.Sprint(c["date"])); err == nil && time.Since(t) < 7*24*time.Hour {
				return true
			}
		}
	}
	return false
}
