package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testApp(t *testing.T) *App {
	d := t.TempDir()
	a := &App{dataDir: d, state: NewStore(filepath.Join(d, "state.json"))}
	a.srv = NewServer(a)
	a.chats = NewChats(filepath.Join(d, "chats"))
	return a
}

func TestAbsturzWirdErkannt(t *testing.T) {
	a := testApp(t)
	a.srv.req = StartReq{Repo: "X/Modell-GGUF", Tag: "Q4_K_M", Label: "Modell"}
	a.srv.log = []string{"srv llama_server: initializing ..."}
	a.srv.remember("loading", "") // so stand es bis 1.3.22 auch bei einem laufenden Download da
	a.checkLastStart()
	if a.last.Crashed || len(a.state.Get().Failed) > 0 {
		t.Fatal("abgebrochener Download gilt als Absturz")
	}
	a.srv.log = append(a.srv.log, "srv load_model: loading model 'X/Modell-GGUF:Q4_K_M'")
	a.srv.remember("loading", "")
	a.checkLastStart() // neuer Programmstart
	if a.last == nil || !a.last.Crashed {
		t.Fatal("Absturz beim Laden nicht erkannt")
	}
	if a.state.Get().Failed["x/modell-gguf:q4_k_m"] == "" {
		t.Error("Modell nicht als gescheitert gemerkt")
	}
	a.checkLastStart()
	if a.last.Crashed {
		t.Error("derselbe Absturz wird beim nächsten Start noch einmal gemeldet")
	}
	a.srv.remember("ready", "")
	if a.state.Get().Failed["x/modell-gguf:q4_k_m"] != "" {
		t.Error("nach erfolgreichem Start noch als gescheitert geführt")
	}
	a.srv.remember("stopped", "")
	a.checkLastStart()
	if a.last.Crashed {
		t.Error("normales Stoppen gilt als Absturz")
	}
}

func TestStartoptionen(t *testing.T) {
	if n := fastCores([]float64{2.3e6, 2.3e6, 3.2e6, 3.2e6, 3.2e6, 3.0e6, 3.0e6, 3.3e6}); n != 6 {
		t.Errorf("schnelle Kerne: %d, erwartet 6", n)
	}
	if n := fastCores([]float64{1.8e6, 1.8e6, 1.8e6, 1.8e6, 1.8e6, 1.8e6, 1.8e6, 3e6}); n != 4 {
		t.Errorf("nur ein schneller Kern: %d, erwartet 4", n)
	}
	hw := HW{CPU: CPU{Fast: 6}, RAM: RAM{TotalGB: 11}}
	got := strings.Join(tuneArgs(loadSmall, hw, true), " ")
	if got != "--parallel 1 --cache-ram 0 --threads 6 --no-repack" {
		t.Error(got)
	}
	if g := strings.Join(tuneArgs(loadFast, hw, true), " "); !strings.HasSuffix(g, "--load-mode none") {
		t.Error(g)
	}
	// Werte aus dem Bericht vom 24.12.: 10,8 GB, davon 4,5 frei
	xi := HW{RAM: RAM{TotalGB: 10.8, FreeGB: 4.5}}
	for _, c := range []struct {
		need         float64
		tight, faild bool
		want         string
	}{{3.5, false, false, loadFast}, {6.6, false, false, loadSmall}, {3.5, true, false, loadSmall}, {3.5, false, true, loadSmall}, {0, false, false, loadSmall}} {
		if g := loadMode(true, xi, StartReq{NeedGB: c.need, Tight: c.tight}, c.faild); g != c.want {
			t.Errorf("%+v: %s", c, g)
		}
	}
	if g := strings.Join(tuneArgs(loadStd, HW{RAM: RAM{TotalGB: 32}}, false), " "); g != "--cache-ram 3276" {
		t.Error(g)
	}
	if s := strings.Join(hideKey([]string{"--api-key", "geheim", "-c", "1"}), " "); strings.Contains(s, "geheim") {
		t.Error("Schlüssel steht im Bericht")
	}
	for s, want := range map[string]bool{`{"modalities":{"vision":true,"audio":false}}`: true, `{"modalities": {"vision": false}}`: false, `{"modalities":["text","image"]}`: true, `{"modalities":["text"]}`: false} {
		if visRe.MatchString(s) != want {
			t.Error("Bilder erkannt?", s)
		}
	}
}

func TestLokaleModelle(t *testing.T) {
	d := t.TempDir()
	mk := func(p string, n int) {
		os.MkdirAll(filepath.Dir(filepath.Join(d, p)), 0o755)
		os.WriteFile(filepath.Join(d, p), make([]byte, n), 0o644)
	}
	mk("models--a--Fertig-GGUF/snapshots/1/m.Q4_K_M.gguf", 60_000_000)
	mk("models--a--Halb-GGUF/blobs/x.downloadInProgress", 2_000_000)
	if !isLocal(d, "a/Fertig-GGUF", "Q4_K_M", false) || isLocal(d, "a/Fertig-GGUF", "Q8_0", false) || isLocal(d, "a/Fertig-GGUF", "Q4_K_M", true) {
		t.Error("fertiges Modell falsch erkannt")
	}
	if isLocal(d, "a/Halb-GGUF", "", false) {
		t.Error("halber Download gilt als fertig")
	}
	l := localModels(d)
	if len(l) != 2 || !l[1].Partial {
		t.Errorf("%+v", l)
	}
	if deleteLocal(d, "*", "a/Fertig-GGUF") == nil {
		t.Error("alles löschen trotz laufendem Modell")
	}
	if err := deleteLocal(d, "*", ""); err != nil || len(localModels(d)) != 0 {
		t.Error("alles löschen geht nicht", err)
	}
}

func TestChats(t *testing.T) {
	a := testApp(t)
	c := a.chats
	msgs := json.RawMessage(`[{"r":"user","c":"Servus"},{"r":"assistant","c":"Hi"}]`)
	if err := c.Save("lokal", Chat{ChatMeta: ChatMeta{ID: "abc123", Title: "Erster"}, Msgs: msgs}); err != nil {
		t.Fatal(err)
	}
	if l := c.List("lokal"); len(l) != 1 || l[0].Count != 2 || l[0].Title != "Erster" {
		t.Errorf("%+v", l)
	}
	if len(c.List("g-anderes1")) != 0 {
		t.Error("fremdes Gerät sieht den Chat")
	}
	os.WriteFile(filepath.Join(c.dir, "lokal", "index.json"), []byte("kaputt"), 0o600)
	if len(c.List("lokal")) != 1 {
		t.Error("Verzeichnis wird nicht neu aufgebaut")
	}
	for _, id := range []string{"../../state", "", "ABC123", "a/b"} {
		if c.Save("lokal", Chat{ChatMeta: ChatMeta{ID: id}, Msgs: msgs}) == nil {
			t.Error("ungültige Kennung angenommen:", id)
		}
		if _, err := c.Get("lokal", id); err == nil {
			t.Error("ungültige Kennung gelesen:", id)
		}
	}
	if fi, _ := os.Stat(c.file("lokal", "abc123")); fi.Mode().Perm() != 0o600 {
		t.Error("Chat ist für andere lesbar")
	}
	if c.Delete("lokal", "abc123") != nil || len(c.List("lokal")) != 0 {
		t.Error("löschen geht nicht")
	}
}
