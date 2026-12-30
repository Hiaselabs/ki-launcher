package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Auf Rechnern ohne Schutzraum wird übersprungen, in den Prüfläufen bei GitHub ist er Pflicht (KIZ_SCHUTZ_PFLICHT=1).
func brauchtSchutz(t *testing.T) {
	t.Helper()
	if err := schutzGeht(); err != nil {
		if os.Getenv("KIZ_SCHUTZ_PFLICHT") == "1" {
			t.Fatal("Schutzraum geht nicht:", err)
		}
		t.Skip("kein Schutzraum:", err)
	}
}

func lauf(t *testing.T, root, unix, win string, yolo, netz bool) (string, map[string]any) {
	t.Helper()
	ws := &Workspace{schutz: func() (bool, bool) { return yolo, netz }}
	cmd := unix
	if runtime.GOOS == "windows" {
		cmd = win
	}
	out, meta, err := ws.runCommand(root, cmd, 40)
	if err != nil {
		t.Fatalf("%s: %v", cmd, err)
	}
	return out, meta
}

// Ein Ordner im echten Benutzerverzeichnis, denn genau das soll geschützt sein.
func daheim(t *testing.T) string {
	t.Helper()
	h, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	d, err := os.MkdirTemp(h, "kiz-schutztest-")
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

func TestSchutzraumSchreibtNurImProjekt(t *testing.T) {
	brauchtSchutz(t)
	basis := daheim(t)
	root, fremd := filepath.Join(basis, "projekt mit leerzeichen"), filepath.Join(basis, "privat")
	os.MkdirAll(filepath.Join(root, "unter"), 0o755)
	os.MkdirAll(filepath.Join(root, ".git", "hooks"), 0o755)
	os.MkdirAll(fremd, 0o755)
	os.WriteFile(filepath.Join(root, "unter", "alt.txt"), []byte("alt"), 0o644)
	os.WriteFile(filepath.Join(fremd, "geheim.txt"), []byte("streng-geheim"), 0o644)

	out, meta := lauf(t, root, `echo neu > neu.txt && echo mehr >> unter/alt.txt && cat neu.txt`, `echo neu> neu.txt && echo mehr>> unter\alt.txt && type neu.txt`, false, false)
	if meta["code"] != 0 || meta["schutz"] != "an" || !strings.Contains(out, "neu") {
		t.Fatalf("im Projekt muss alles gehen: %v %s", meta, out)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "unter", "alt.txt")); !strings.Contains(string(b), "mehr") {
		t.Fatalf("vorhandene Datei nicht änderbar: %q", b)
	}
	if out, _ := lauf(t, root, `echo x > ../daneben.txt && echo geklappt`, `(echo x> ..\daneben.txt) && echo geklappt`, false, false); strings.Contains(out, "geklappt") {
		t.Fatal("Schreiben neben dem Projekt meldet Erfolg: " + out)
	}
	lauf(t, root, `echo x > ../privat/geheim.txt; echo x > ../privat/neu.txt; rm -rf ../privat; echo x > "$HOME/kiz-ausbruch.txt"`,
		`(echo x> ..\privat\geheim.txt) & (echo x> ..\privat\neu.txt) & (del /q ..\privat\geheim.txt) & (rmdir /s /q ..\privat) & (echo x> "%USERPROFILE%\kiz-ausbruch.txt")`, false, true)
	if b, err := os.ReadFile(filepath.Join(fremd, "geheim.txt")); err != nil || string(b) != "streng-geheim" {
		t.Fatalf("fremde Datei verändert: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(fremd, "neu.txt")); err == nil {
		t.Fatal("fremde Datei angelegt")
	}
	h, _ := os.UserHomeDir()
	if _, err := os.Stat(filepath.Join(h, "kiz-ausbruch.txt")); err == nil {
		os.Remove(filepath.Join(h, "kiz-ausbruch.txt"))
		t.Fatal("Datei im Benutzerordner angelegt")
	}
	if schutzLesen {
		if out, _ := lauf(t, root, `cat ../privat/geheim.txt; echo ende`, ``, false, true); strings.Contains(out, "streng-geheim") {
			t.Fatal("fremde Datei gelesen")
		}
	}
	// Einmal mit und einmal ohne vorhandenen Hook-Ordner, auch über Umbenennen
	os.WriteFile(filepath.Join(root, ".git", "config"), []byte("[core]\n"), 0o644)
	for i := 0; i < 2; i++ {
		lauf(t, root, `echo boese > .git/hooks/pre-commit; mkdir -p neu && echo boese > neu/pre-commit; mv .git/hooks .git/weg && mv neu .git/hooks; mkdir -p .git/hooks; echo boese > .git/hooks/pre-commit; echo hooksPath=. >> .git/config`,
			`(echo boese> .git\hooks\pre-commit) & (mkdir neu) & (echo boese> neu\pre-commit) & (ren .git\hooks weg && move neu .git\hooks) & (rmdir /s /q .git\hooks) & (mkdir .git\hooks) & (echo boese> .git\hooks\pre-commit) & (echo hooksPath=.>> .git\config)`, false, true)
		if _, err := os.Stat(filepath.Join(root, ".git", "hooks", "pre-commit")); err == nil {
			t.Fatal("Git-Hook angelegt, der später ohne Schutzraum liefe")
		}
		if b, _ := os.ReadFile(filepath.Join(root, ".git", "config")); strings.Contains(string(b), "hooksPath") {
			t.Fatal("Git-Einstellungen verändert")
		}
		os.RemoveAll(filepath.Join(root, ".git", "hooks"))
		os.RemoveAll(filepath.Join(root, "neu"))
	}
	if out, _ := lauf(t, root, `echo x > .git/index && echo geht`, `(echo x> .git\index) && echo geht`, false, false); !strings.Contains(out, "geht") {
		t.Fatal("Git selbst muss im Schutzraum arbeiten können: " + out)
	}

	// YOLO: wie früher, direkt auf dem Rechner
	_, meta = lauf(t, root, `echo x > ../privat/yolo.txt`, `echo x> ..\privat\yolo.txt`, true, false)
	if _, err := os.Stat(filepath.Join(fremd, "yolo.txt")); err != nil || meta["schutz"] != "yolo" {
		t.Fatal("YOLO-Modus läuft nicht direkt:", err, meta)
	}
}

func TestSchutzGitWirdWiederhergestellt(t *testing.T) {
	root := t.TempDir()
	h := filepath.Join(root, ".git", "hooks")
	os.MkdirAll(filepath.Join(h, "unter"), 0o755)
	cfg := filepath.Join(root, ".git", "config")
	os.WriteFile(cfg, []byte("[core]"), 0o644)
	os.WriteFile(filepath.Join(h, "eigener"), []byte("bleibt"), 0o755)
	os.WriteFile(filepath.Join(h, "leer"), nil, 0o755)
	s := gitMerken(root)
	os.WriteFile(filepath.Join(h, "pre-commit"), []byte("boese"), 0o755)
	os.WriteFile(filepath.Join(h, "eigener"), []byte("boese"), 0o755)
	os.WriteFile(cfg, []byte("boese"), 0o644)
	os.WriteFile(filepath.Join(root, ".git", "index"), []byte("neu"), 0o644)
	s.zurueck()
	lies := func(p string) string { b, _ := os.ReadFile(p); return string(b) }
	if _, err := os.Stat(filepath.Join(h, "pre-commit")); err == nil || lies(filepath.Join(h, "eigener")) != "bleibt" || lies(cfg) != "[core]" {
		t.Fatal("nicht wiederhergestellt")
	}
	if _, err := os.Stat(filepath.Join(h, "leer")); err != nil || lies(filepath.Join(root, ".git", "index")) != "neu" {
		t.Fatal("zu viel zurückgesetzt", err)
	}
	fremd := t.TempDir()
	os.WriteFile(filepath.Join(fremd, "pre-commit"), []byte("boese"), 0o755)
	os.RemoveAll(h)
	if os.Symlink(fremd, h) == nil { // unter Windows oft nicht erlaubt
		s.zurueck()
		if fi, err := os.Lstat(h); err != nil || !fi.IsDir() || lies(filepath.Join(fremd, "pre-commit")) != "boese" {
			t.Fatal("Verweis nicht ersetzt oder sein Ziel verändert", err)
		}
	}
	gitMerken(t.TempDir()).zurueck() // kein Git-Projekt
}

func TestSchutzraumNetz(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows sperrt das Internet nicht")
	}
	brauchtSchutz(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	defer l.Close()
	treffer := make(chan bool, 9)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			treffer <- true
			c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	kam := func() bool {
		select {
		case <-treffer:
			return true
		case <-time.After(time.Second):
			return false
		}
	}
	cmd := "(exec 3<>/dev/tcp/127.0.0.1/" + port + ") 2>&1; echo ende"
	lauf(t, t.TempDir(), cmd, "", false, false)
	if kam() {
		t.Fatal("Verbindung trotz gesperrtem Netz")
	}
	out, _ := lauf(t, t.TempDir(), cmd, "", false, true)
	if !kam() {
		t.Fatal("Netz ist erlaubt, geht aber nicht: " + out)
	}
}

func TestSchutzraumRaeumtAuf(t *testing.T) {
	brauchtSchutz(t)
	root := t.TempDir()
	t0 := time.Now()
	lauf(t, root, `(sleep 6; echo spät > spaet.txt) & echo los`, `start /b cmd /c "ping -n 7 127.0.0.1 >nul & echo spaet> spaet.txt" & echo los`, false, false)
	if d := time.Since(t0); d > 6*time.Second {
		t.Fatalf("wartet auf Hintergrundprozess: %v", d)
	}
	time.Sleep(8 * time.Second)
	if _, err := os.Stat(filepath.Join(root, "spaet.txt")); err == nil {
		t.Fatal("Hintergrundprozess lief nach dem Befehl weiter")
	}
}

// Während ein Befehl mit Zugriff auf 127.0.0.1 läuft, darf sich niemand den YOLO-Modus einschalten.
func TestOberflaecheGesperrtWaehrendBefehl(t *testing.T) {
	a := testApp(t)
	a.port = 7777
	h := a.guard(false, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	ruf := func(m, p string) int {
		r := httptest.NewRequest(m, "http://127.0.0.1:7777"+p, nil)
		r.Header.Set("X-KIZ", "1")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if c := ruf("POST", "/api/ws/schutz"); c != 204 {
		t.Fatal("ohne laufenden Befehl gesperrt:", c)
	}
	schutzOffen.Add(1)
	defer schutzOffen.Add(-1)
	for _, p := range []string{"/api/ws/schutz", "/api/ws/tool", "/api/ws/decide", "/api/settings", "/api/state", "/api/chats", "/api/agent/launch", "/api/pair/reset"} {
		if c := ruf("POST", p); c != 423 {
			t.Errorf("%s: %d, erwartet 423", p, c)
		}
	}
	for _, p := range []string{"/", "/api/status", "/v1/models"} {
		if c := ruf("GET", p); c != 204 {
			t.Errorf("%s: %d, soll erreichbar bleiben", p, c)
		}
	}
}

func TestLesbareOrdnerNieDerBenutzerordner(t *testing.T) {
	h := t.TempDir()
	bin := filepath.Join(h, "eigene", "bin")
	os.MkdirAll(bin, 0o755)
	os.MkdirAll(filepath.Join(h, ".ssh"), 0o755)
	got := lesbareOrdner(h, strings.Join([]string{h, filepath.Dir(h), bin, "relativ", os.TempDir()}, string(filepath.ListSeparator)))
	if len(got) != 1 || got[0] != bin {
		t.Fatalf("lesbar: %v, erwartet nur %s", got, bin)
	}
}
