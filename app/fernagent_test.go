package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestFernAgent(t *testing.T) {
	a := testApp(t)
	a.ws = &Workspace{schutz: func() (bool, bool) { return true, false }}
	proj, fremd := t.TempDir(), t.TempDir()
	tok := newToken()
	a.state.Update(func(s *State) {
		s.Devices = []PairedDevice{{ID: "abc", Hash: hashToken(tok), Name: "Android-Handy"}}
		s.Recent = []string{proj}
	})
	lan, pc := a.handler(true), a.handler(false)
	call := func(h http.Handler, path, body string) (int, string) {
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Host, r.RemoteAddr = "127.0.0.1:7777", "192.168.1.20:5000"
		r.Header.Set("X-KIZ", "1")
		r.AddCookie(&http.Cookie{Name: "kiz_t", Value: tok})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	js := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	marke := filepath.Join(proj, "marke.txt")
	befehl := "echo hallo> marke.txt"
	if runtime.GOOS != "windows" {
		befehl = "echo hallo > marke.txt"
	}
	tool := js(map[string]any{"root": proj, "tool": "run_command", "args": map[string]any{"command": befehl}})

	// ab Werk aus: nichts geht
	for _, p := range []string{"/api/ws/open", "/api/ws/tool", "/api/ws/undo"} {
		if c, _ := call(lan, p, tool); c != 403 {
			t.Fatalf("%s ohne Freigabe: %d", p, c)
		}
	}
	// ein Gerät kann die Freigabe nicht selbst erteilen
	if c, _ := call(lan, "/api/settings", `{"lanAgent":true}`); c != 403 || a.fern.On() {
		t.Fatal("Gerät schaltet den Agenten selbst ein")
	}
	if c, _ := call(pc, "/api/settings", `{"lanAgent":true}`); c != 200 || !a.fern.On() {
		t.Fatal("PC kann nicht einschalten")
	}
	// nur Ordner, die am PC schon offen waren
	if c, _ := call(lan, "/api/ws/open", js(map[string]string{"folder": fremd})); c != 403 {
		t.Fatal("fremder Ordner geöffnet", c)
	}
	if c, b := call(lan, "/api/ws/open", js(map[string]string{"folder": proj})); c != 200 {
		t.Fatal("bekannter Ordner", c, b)
	}
	// Befehl wartet auf den PC; selbst bestätigen geht nicht
	entscheide := func(ok bool) string {
		done := make(chan string, 1)
		go func() { _, b := call(lan, "/api/ws/tool", tool); done <- b }()
		var id string
		for i := 0; i < 200 && id == ""; i++ {
			if p := a.fern.Pending(); len(p) > 0 {
				id = p[0].ID
			}
			time.Sleep(5 * time.Millisecond)
		}
		if _, err := os.Stat(marke); err == nil {
			t.Fatal("Befehl lief ohne Bestätigung")
		}
		if c, _ := call(lan, "/api/ws/decide", js(map[string]any{"id": id, "ok": true})); c != 403 {
			t.Fatal("Gerät bestätigt sich selbst")
		}
		if c, b := call(pc, "/api/ws/decide", js(map[string]any{"id": id, "ok": ok})); c != 200 {
			t.Fatal(b)
		}
		return <-done
	}
	if b := entscheide(false); !strings.Contains(b, "abgelehnt") {
		t.Fatal(b)
	}
	if _, err := os.Stat(marke); err == nil {
		t.Fatal("abgelehnter Befehl lief trotzdem")
	}
	if b := entscheide(true); !strings.Contains(b, `"ok":true`) {
		t.Fatal(b)
	}
	if _, err := os.Stat(marke); err != nil {
		t.Fatal("erlaubter Befehl lief nicht")
	}
	// keine Antwort heißt nein, Ausschalten lehnt Wartendes ab
	if ok, _ := a.fern.Ask(context.Background(), "x", proj, "x", 20*time.Millisecond); ok || len(a.fern.Pending()) != 0 {
		t.Fatal("Zeitablauf")
	}
	go func() { time.Sleep(30 * time.Millisecond); a.fern.Set(false) }()
	if ok, _ := a.fern.Ask(context.Background(), "x", proj, "x", 5*time.Second); ok {
		t.Fatal("nach dem Ausschalten erlaubt")
	}
	// neuer Programmstart: wieder aus
	b := &App{state: NewStore(filepath.Join(a.dataDir, "state.json"))}
	if b.fern.On() {
		t.Fatal("Freigabe überlebt Neustart")
	}
}
