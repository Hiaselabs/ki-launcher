package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestPairing(t *testing.T) {
	a := &App{chats: NewChats(t.TempDir()), state: NewStore(filepath.Join(t.TempDir(), "state.json"))}
	code, until := a.pairCode()
	if len(code) != 6 || until.IsZero() {
		t.Fatal("Code", code)
	}
	pair := func(c string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/pair", strings.NewReader(`{"code":"`+c+`"}`))
		r.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 15)")
		w := httptest.NewRecorder()
		a.apiPair(w, r)
		return w
	}
	if w := pair("000000"); w.Code != 403 && code != "000000" {
		t.Fatal("falscher Code angenommen")
	}
	w := pair(code)
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	ck := w.Result().Cookies()
	if len(ck) != 1 || !ck[0].HttpOnly || ck[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("Cookie", ck)
	}
	// Code ist verbraucht
	if w := pair(code); w.Code == 200 {
		t.Fatal("Code zweimal benutzbar")
	}
	// Token wird nur als Hash gespeichert
	st := a.state.Get()
	if len(st.Devices) != 1 || st.Devices[0].Name != "Android-Handy" || st.Devices[0].Hash == ck[0].Value {
		t.Fatal("Gerät", st.Devices)
	}
	req := httptest.NewRequest("GET", "/api/status", nil)
	req.AddCookie(ck[0])
	if !a.tokenOK(req) {
		t.Fatal("Token nicht erkannt")
	}
	// einzelnes Gerät abmelden
	rr := httptest.NewRecorder()
	a.apiPairReset(rr, httptest.NewRequest("POST", "/api/pair/reset", strings.NewReader(`{"id":"`+st.Devices[0].ID+`"}`)))
	if a.tokenOK(req) {
		t.Fatal("abgemeldetes Gerät kommt noch rein")
	}
}

func TestPrivateAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"192.168.1.20:5000": true, "10.0.0.3:1": true, "172.20.1.1:1": true, "100.101.1.2:1": true,
		"[fe80::1]:1": true, "[fd00::5]:1": true, "127.0.0.1:1": true,
		"8.8.8.8:1": false, "172.32.0.1:1": false, "[2a00:1450::1]:1": false,
	} {
		if privateAddr(addr) != want {
			t.Errorf("%s: erwartet %v", addr, want)
		}
	}
}

// Ein gekoppeltes Gerät darf den Kopplungscode nicht lesen, sonst könnte es weitere Geräte koppeln.
func TestStateHidesPairCode(t *testing.T) {
	a := &App{state: NewStore(filepath.Join(t.TempDir(), "state.json"))}
	code, _ := a.pairCode()
	a.state.Update(func(s *State) { s.Devices = []PairedDevice{{ID: "abc123", Hash: "geheimerhash"}} })
	get := func(remote bool) string {
		r := httptest.NewRequest("GET", "/api/state", nil)
		if remote {
			r = r.WithContext(context.WithValue(r.Context(), remoteKey{}, true))
		}
		w := httptest.NewRecorder()
		a.apiState(w, r)
		return w.Body.String()
	}
	if s := get(true); strings.Contains(s, code) || strings.Contains(s, "geheimerhash") {
		t.Fatal("Code oder Geräteliste gehen übers Heimnetz raus")
	}
	if !strings.Contains(get(false), code) {
		t.Fatal("am PC selbst fehlt der Code")
	}
}

// Get liefert eine Kopie: Spätere Änderungen dürfen sie nicht mehr verändern.
func TestStoreGetIsCopy(t *testing.T) {
	st := NewStore(filepath.Join(t.TempDir(), "state.json"))
	st.Update(func(s *State) { s.Devices = []PairedDevice{{ID: "a"}, {ID: "b"}}; s.Recent = []string{"x"} })
	c := st.Get()
	st.Update(func(s *State) { s.Devices = append(s.Devices[:0], s.Devices[1:]...); s.Recent[0] = "y" })
	if c.Devices[0].ID != "a" || c.Recent[0] != "x" {
		t.Fatal("Kopie wurde nachträglich verändert", c.Devices, c.Recent)
	}
}
