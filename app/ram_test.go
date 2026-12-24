package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestMain spielt auf Wunsch selbst llama-server: lädt eine Datei, hängt beim ersten Mal, lädt dann in den RAM.
func TestMain(m *testing.M) {
	if os.Getenv("KIZ_TESTSERVER") == "" {
		os.Exit(m.Run())
	}
	port := ""
	for i, a := range os.Args {
		if a == "--port" {
			port = os.Args[i+1]
		}
	}
	if port == "" { // Abfrage der Geräteliste
		os.Exit(0)
	}
	fmt.Println("0.00.002 I srv  llama_server: initializing ...")
	// Wie das echte llama-server: Der HTTP-Dienst läuft schon vor dem Download und meldet 503, bis das Modell bereit ist
	ready := false
	http.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if !ready {
			w.WriteHeader(503)
		}
	})
	go http.ListenAndServe("127.0.0.1:"+port, nil)
	blobs := filepath.Join(os.Getenv("LLAMA_CACHE"), "models--X--Modell-GGUF", "blobs")
	os.MkdirAll(blobs, 0o755)
	part, chunk := filepath.Join(blobs, "abc.downloadInProgress"), make([]byte, 10_000_000)
	for i := 0; ; i++ {
		if _, err := os.Stat(filepath.Join(blobs, "abc")); err == nil {
			break // schon geladen
		}
		fi, err := os.Stat(part)
		if err == nil && fi.Size() >= 80_000_000 {
			break
		}
		if i == 3 && fi.Size() < 40_000_000 {
			time.Sleep(time.Hour) // Verbindung hängt
		}
		f, _ := os.OpenFile(part, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		f.Write(chunk)
		f.Close()
		time.Sleep(700 * time.Millisecond)
	}
	os.Rename(part, filepath.Join(blobs, "abc"))
	fmt.Println("0.09.001 I srv    load_model: loading model 'X/Modell-GGUF:Q4_K_M'")
	var ram [][]byte
	for i := 0; i < 8; i++ {
		b := make([]byte, 10_000_000)
		for j := range b {
			b[j] = 1
		}
		ram = append(ram, b)
		time.Sleep(500 * time.Millisecond)
	}
	ready = true
	time.Sleep(20 * time.Second)
	fmt.Println(len(ram))
}

func TestLadenHaengenRam(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("braucht /proc oder ps")
	}
	t.Setenv("KIZ_TESTSERVER", "1")
	old := stallAfter
	stallAfter = 3 * time.Second
	defer func() { stallAfter = old }()
	a := testApp(t)
	a.hw = NewHWCache(a)
	a.cat = &CatalogSvc{}
	a.rt = &Runtime{dir: t.TempDir(), bin: os.Args[0], ver: "b99999", verAt: time.Now()}
	a.srv.Start(StartReq{Repo: "X/Modell-GGUF", Tag: "Q4_K_M", Label: "Modell", Ctx: 512, ExpectGB: 0.08})
	defer a.srv.Stop()
	order, pct := []string{}, 0.0
	for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
		st := a.srv.Status()
		ph := st["phase"].(string)
		if n := len(order); n == 0 || order[n-1] != ph {
			order = append(order, ph)
		}
		if ph == "loading" {
			if d := st["doneGB"].(float64); d != 0.08 {
				t.Fatalf("beim Laden in den RAM erst %v GB da", d)
			}
			pct = max(pct, st["loadPct"].(float64))
		}
		if ph == "ready" || ph == "error" {
			break
		}
	}
	st := a.srv.Status()
	t.Log(order, "RAM-Balken bis", pct, "%, Modell-RAM", st["memGB"], "Neuverbindungen", st["retries"])
	if st["phase"] != "ready" || st["retries"] != 1 || pct < 60 || st["memGB"].(float64) < 0.07 {
		t.Fatalf("Stand %v, Fehler %v, Protokoll %v", st["phase"], st["error"], st["log"])
	}
}

func TestModellgroesse(t *testing.T) {
	d := t.TempDir()
	r := filepath.Join(d, "models--X--Modell-GGUF")
	w := func(rel string, n int, age time.Duration) {
		p := filepath.Join(r, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, make([]byte, n), 0o644)
		at := time.Now().Add(-age)
		os.Chtimes(p, at, at)
	}
	w("blobs/fertig", 3000, time.Hour)
	w("blobs/andere", 5000, time.Hour)
	w("blobs/alt.downloadInProgress", 700, time.Hour)
	w("blobs/neu.downloadInProgress", 200, 0)
	os.MkdirAll(filepath.Join(r, "snapshots/1"), 0o755)
	if os.Symlink("../../blobs/fertig", filepath.Join(r, "snapshots/1/m.Q4_K_M.gguf")) != nil {
		t.Skip("keine Verweise")
	}
	os.Symlink("../../blobs/andere", filepath.Join(r, "snapshots/1/m.Q8_0.gguf"))
	if n, _ := modelBytes(d, "x/modell-gguf", "Q4_K_M", false, time.Now()); n != 3200 {
		t.Errorf("%d Bytes, erwartet 3200", n)
	}
	if n, _ := modelBytes(d, "x/anderes-gguf", "Q4_K_M", false, time.Now()); n != 0 {
		t.Errorf("fremdes Modell mitgezählt: %d", n)
	}
}

// Wird der RAM knapp, stoppt die App selbst, versucht es einmal sparsam und meldet dann den Grund.
func TestNotbremse(t *testing.T) {
	if total, _ := memNow(); total <= 0 || runtime.GOOS != "linux" {
		t.Skip("braucht /proc/meminfo")
	}
	t.Setenv("KIZ_TESTSERVER", "1")
	oldP, oldB := phone, brakeGB
	phone, brakeGB = true, func(float64) float64 { return 1e9 }
	defer func() { phone, brakeGB = oldP, oldB }()
	a := testApp(t)
	a.hw = NewHWCache(a)
	a.cat = &CatalogSvc{}
	a.rt = &Runtime{dir: t.TempDir(), bin: os.Args[0], ver: "b99999", verAt: time.Now()}
	blobs := filepath.Join(a.dataDir, "models", "models--X--Modell-GGUF", "blobs")
	os.MkdirAll(blobs, 0o755)
	os.WriteFile(filepath.Join(blobs, "abc.downloadInProgress"), make([]byte, 80_000_000), 0o644)
	req := StartReq{Repo: "X/Modell-GGUF", Tag: "Q4_K_M", Label: "Modell", Ctx: 512, ExpectGB: 0.08, NeedGB: 0.1}
	a.srv.Start(req)
	defer a.srv.Stop()
	modes := []string{}
	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		st := a.srv.Status()
		if m := st["mode"].(string); m != "" && (len(modes) == 0 || modes[len(modes)-1] != m) {
			modes = append(modes, m)
		}
		if st["phase"] == "error" || st["phase"] == "ready" {
			break
		}
	}
	st := a.srv.Status()
	if st["phase"] != "error" || !strings.Contains(fmt.Sprint(st["error"]), "rechtzeitig gestoppt") || strings.Join(modes, " ") != "schnell sparsam" {
		t.Fatalf("%v %v %v\n%v", st["phase"], st["error"], modes, st["log"])
	}
	if a.state.Get().Failed[req.key()] == "" {
		t.Error("nicht als gescheitert vermerkt")
	}
}
