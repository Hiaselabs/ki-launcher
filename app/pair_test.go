package main

import (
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
