package main

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// Der Coding-Agent von anderen Geräten aus: ab Werk aus und nach jedem Programmstart wieder aus.
// Auch eingeschaltet laufen Befehle erst, wenn sie jemand am PC bestätigt hat.

const askTTL = 3 * time.Minute

type remoteAsk struct {
	ID      string `json:"id"`
	Device  string `json:"device"`
	Root    string `json:"root"`
	Command string `json:"command"`
	ch      chan bool
}

type FernAgent struct {
	mu   sync.Mutex
	on   bool
	asks []*remoteAsk
}

func (f *FernAgent) On() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.on }

func (f *FernAgent) Set(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.on = on
	if !on {
		for _, q := range f.asks {
			q.ch <- false
		}
		f.asks = nil
	}
}

func (f *FernAgent) Pending() []remoteAsk {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []remoteAsk{}
	for _, q := range f.asks {
		out = append(out, remoteAsk{ID: q.ID, Device: q.Device, Root: q.Root, Command: q.Command})
	}
	return out
}

func (f *FernAgent) take(id string) *remoteAsk {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, q := range f.asks {
		if q.ID == id {
			f.asks = append(f.asks[:i:i], f.asks[i+1:]...)
			return q
		}
	}
	return nil
}

// Ask wartet, bis der Befehl am PC erlaubt oder abgelehnt wurde. Ohne Antwort gilt er als abgelehnt.
func (f *FernAgent) Ask(ctx context.Context, device, root, command string, ttl time.Duration) (bool, string) {
	q := &remoteAsk{ID: newToken()[:16], Device: device, Root: root, Command: command, ch: make(chan bool, 1)}
	f.mu.Lock()
	if !f.on || len(f.asks) >= 5 {
		f.mu.Unlock()
		return false, "Am PC warten schon zu viele Befehle auf eine Antwort, oder der Agent wurde dort ausgeschaltet."
	}
	f.asks = append(f.asks, q)
	f.mu.Unlock()
	t := time.NewTimer(ttl)
	defer t.Stop()
	select {
	case ok := <-q.ch:
		if ok {
			return true, ""
		}
		return false, "Der Befehl wurde am PC abgelehnt."
	case <-ctx.Done():
		f.take(q.ID)
		return false, "Verbindung getrennt."
	case <-t.C:
		f.take(q.ID)
		return false, "Am PC hat niemand den Befehl bestätigt. Öffne dort die KI-Zentrale und versuch es noch einmal."
	}
}

// apiWsDecide: Antwort vom PC auf einen Befehl, den ein anderes Gerät ausführen möchte.
func (a *App) apiWsDecide(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
		OK bool   `json:"ok"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if isRemote(r) {
		writeJSON(w, 403, map[string]any{"error": "Das geht nur direkt am PC."})
		return
	}
	q := a.fern.take(req.ID)
	if q == nil {
		writeJSON(w, 404, map[string]any{"error": "Diese Anfrage ist schon abgelaufen."})
		return
	}
	q.ch <- req.OK
	logf("Agent", "info", "Befehl von %s %s: %s", q.Device, map[bool]string{true: "erlaubt", false: "abgelehnt"}[req.OK], q.Command)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) deviceNameOf(r *http.Request) string {
	id := a.deviceID(r)
	for _, d := range a.state.Get().Devices {
		if d.ID == id {
			return d.Name
		}
	}
	return "einem Gerät"
}
