package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLogbuch(t *testing.T) {
	dir := t.TempDir()
	l := &Logbuch{next: 1, wake: make(chan struct{})}
	l.add("Start", "info", "vor dem Öffnen")
	l.open(dir)
	l.add("Modell", "fehler", "Zeile\nmit\tUmbruch")
	lines, last, wake := l.after(0)
	if len(lines) != 2 || last != 2 || strings.ContainsAny(lines[1].Msg, "\n\t") {
		t.Fatalf("%+v %d", lines, last)
	}
	go l.add("Modell", "ok", "live")
	select {
	case <-wake:
	case <-time.After(2 * time.Second):
		t.Fatal("neue Zeile weckt niemanden")
	}
	if n, _, _ := l.after(2); len(n) != 1 || n[0].Msg != "live" {
		t.Fatalf("%+v", n)
	}
	// Neuer Programmlauf: Der alte bleibt lesbar und ist markiert
	m := &Logbuch{next: 1, wake: make(chan struct{})}
	m.open(dir)
	m.add("Start", "info", "neu")
	lines, _, _ = m.after(0)
	if len(lines) != 4 || !lines[0].Old || lines[3].Old {
		t.Fatalf("%+v", lines)
	}
	// Zeilennummer aus einem früheren Lauf: alles von vorn statt nichts
	if n, _, _ := m.after(999); len(n) != 4 {
		t.Errorf("%d Zeilen", len(n))
	}
	m.size = logFileMax + 1
	m.add("Start", "info", "neue Datei")
	if _, err := os.Stat(filepath.Join(dir, "protokoll.log.alt")); err != nil {
		t.Error("Datei wächst endlos")
	}
	m.clear()
	if n, _, _ := m.after(0); len(n) != 0 {
		t.Error("nicht geleert")
	}
}

func TestLogRemote(t *testing.T) {
	if !lanBlocked["POST /api/log"] {
		t.Error("fremde Geräte dürfen ins Protokoll schreiben")
	}
	a := &App{}
	w := httptest.NewRecorder()
	a.apiLog(w, httptest.NewRequest("GET", "/api/log?after=0", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"last"`) {
		t.Error(w.Body.String())
	}
}

func TestOverall(t *testing.T) {
	p, s := overall(map[string]any{"phase": "downloading", "label": "Granite", "totalGB": 2.2, "doneGB": 1.1})
	if p != 50 || s != "Granite: 50 % von 2,2 GB geladen" {
		t.Error(p, s)
	}
	if p, _ := overall(map[string]any{"phase": "idle"}); p != -2 {
		t.Error(p)
	}
}
