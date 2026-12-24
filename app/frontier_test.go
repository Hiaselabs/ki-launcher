package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFrontier(t *testing.T) {
	body := `{"stand":"2026-12-22","modelle":[{"name":"A","datum":"2026-12-18","offen":"ja","index_v5":34},{"name":"B"},{"name":"C"},{"name":"D"},{"name":"E"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
	defer srv.Close()
	old := frontierURL
	frontierURL = srv.URL
	defer func() { frontierURL = old }()
	dir := t.TempDir()
	f := NewFrontier(dir)
	f.Refresh()
	if f.err != "" || f.data.Stand != "2026-12-22" || f.data.Modelle[0].IndexV5 != 34 {
		t.Fatalf("%+v %s", f.data, f.err)
	}
	body = `<html>kaputt</html>`
	f.Refresh()
	if f.err == "" || len(f.data.Modelle) != 5 {
		t.Error("kaputte Antwort hat den guten Stand ersetzt")
	}
	if g := NewFrontier(dir); g.data.Stand != "2026-12-22" {
		t.Error("Stand nach Neustart weg")
	}
}
