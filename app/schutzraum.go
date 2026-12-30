package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Schutzraum für die Befehle des Coding-Agents. Ab Werk an: Befehle können nur im Projektordner schreiben.
// Der YOLO-Modus schaltet ihn ab, dann läuft jeder Befehl direkt auf dem Rechner. Gibt es auf einem System
// keinen Schutzraum, läuft im Schutzraum-Modus gar nichts, statt den Schutz still wegzulassen.
//
//	Linux:   bubblewrap, nur Projekt und Programme sichtbar, Internet abschaltbar
//	Mac:     sandbox-exec, Benutzerordner nicht lesbar, Internet abschaltbar
//	Windows: niedrige Integritätsstufe, schreiben nur im Projekt; lesen und Internet bleiben möglich

type schutzStand struct {
	Yolo     bool   `json:"yolo"`
	Netz     bool   `json:"netz"`   // Internet im Schutzraum erlaubt
	OK       bool   `json:"ok"`     // Schutzraum funktioniert auf diesem Rechner
	Grund    string `json:"grund"`  // warum nicht, mit Abhilfe
	Lesen    bool   `json:"lesen"`  // hält der Schutzraum auch vom Lesen anderer Ordner ab?
	NetzZu   bool   `json:"netzZu"` // lässt sich das Internet sperren?
	Geprueft bool   `json:"geprueft"`
}

// Umgebung, in der ein Befehl läuft. aufraeumen beendet alles, was der Befehl im Hintergrund gestartet hat.
type schutzLauf struct {
	cmd        *exec.Cmd
	gestartet  func() error
	aufraeumen func()
}

var schutzProbe struct {
	mu   sync.Mutex
	wann time.Time
	err  error
	da   bool
}

// schutzGeht probiert den Schutzraum wirklich aus. Erfolg gilt bis zum Programmende, ein Fehlschlag kurz,
// damit eine Nachinstallation ohne Neustart erkannt wird.
func schutzGeht() error {
	schutzProbe.mu.Lock()
	defer schutzProbe.mu.Unlock()
	if schutzProbe.da && (schutzProbe.err == nil || time.Since(schutzProbe.wann) < 20*time.Second) {
		return schutzProbe.err
	}
	schutzProbe.err = schutzTest()
	schutzProbe.da, schutzProbe.wann = true, time.Now()
	return schutzProbe.err
}

func schutzTest() error {
	dir, err := os.MkdirTemp("", "kiz-probe-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	l, err := schutzStart(dir, "echo kiz-ok", false, agentEnv(os.Environ()))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, _, _, err := laufen(ctx, l)
	if err != nil {
		return schutzHilfe(err.Error())
	}
	if !strings.Contains(string(out), "kiz-ok") {
		return schutzHilfe(strings.TrimSpace(decodeOutput(out)))
	}
	return nil
}

func (a *App) schutz() schutzStand {
	st := a.state.Get()
	s := schutzStand{Yolo: st.Yolo, Netz: st.SchutzNetz, Lesen: schutzLesen, NetzZu: schutzNetz}
	if platformName() == "android" {
		return s
	}
	if schutzProbe.mu.TryLock() { // die Statusabfrage wartet nie auf die Probe
		s.Geprueft = schutzProbe.da
		s.OK = schutzProbe.da && schutzProbe.err == nil
		if schutzProbe.err != nil {
			s.Grund = schutzProbe.err.Error()
			if time.Since(schutzProbe.wann) > 20*time.Second {
				go schutzGeht()
			}
		}
		schutzProbe.mu.Unlock()
	}
	return s
}

// apiWsSchutz stellt Schutzraum oder YOLO-Modus ein. Nur direkt am PC (lanBlocked).
func (a *App) apiWsSchutz(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Yolo *bool `json:"yolo"`
		Netz *bool `json:"netz"`
	}
	if r.Method != "POST" || !readJSON(w, r, &req) {
		return
	}
	a.state.Update(func(s *State) {
		if req.Yolo != nil {
			s.Yolo = *req.Yolo
		}
		if req.Netz != nil {
			s.SchutzNetz = *req.Netz
		}
	})
	if req.Yolo != nil {
		logf("Agent", map[bool]string{true: "warn", false: "info"}[*req.Yolo], "%s", map[bool]string{true: "YOLO-Modus an, Befehle laufen ohne Schutzraum", false: "Schutzraum an"}[*req.Yolo])
	}
	schutzGeht()
	writeJSON(w, 200, a.schutz())
}

// ---------- Schutz der eigenen Oberfläche ----------

// Ein Befehl im Schutzraum kann je nach System trotzdem 127.0.0.1 erreichen, also auch die KI-Zentrale selbst.
// Sonst könnte er sich dort einfach den YOLO-Modus einschalten. Solange so ein Befehl läuft, nimmt die Oberfläche
// deshalb am PC keine Einstellungen und Agent-Aufträge an und gibt weder Kopplungscode noch Chats heraus.
var schutzOffen atomic.Int32

func schutzSperrt(r *http.Request) bool {
	if schutzOffen.Load() == 0 || !strings.HasPrefix(r.URL.Path, "/api/") {
		return false
	}
	switch r.URL.Path {
	case "/api/status", "/api/ping", "/api/hw", "/api/catalog", "/api/frontier", "/api/local", "/api/model/stop", "/api/log":
		return false
	}
	return true
}

// ---------- Ausführen ----------

// gitGeschuetzt nennt, was Git später außerhalb des Schutzraums ausführt. Darin darf ein Befehl nichts ändern.
// Fehlt der Hook-Ordner in einem Git-Projekt, wird er leer angelegt, sonst könnte ihn der Befehl selbst anlegen.
func gitGeschuetzt(root string) []string {
	g := filepath.Join(root, ".git")
	if fi, err := os.Lstat(g); err != nil || !fi.IsDir() {
		return nil
	}
	os.MkdirAll(filepath.Join(g, "hooks"), 0o755)
	var out []string
	for _, n := range []string{"hooks", "config"} {
		if _, err := os.Lstat(filepath.Join(g, n)); err == nil {
			out = append(out, filepath.Join(g, n))
		}
	}
	return out
}

// gitStand merkt sich die geschützten Git-Dateien vor einem Befehl und stellt sie danach wieder her.
type gitStand struct {
	root    string
	dateien map[string][]byte // Pfad ab .git, nil steht für einen Ordner
}

func gitMerken(root string) *gitStand {
	if len(gitGeschuetzt(root)) == 0 {
		return nil
	}
	return &gitStand{root, gitLesen(root)}
}

func gitLesen(root string) map[string][]byte {
	out := map[string][]byte{}
	g := filepath.Join(root, ".git")
	if b, err := os.ReadFile(filepath.Join(g, "config")); err == nil {
		out["config"] = b
	}
	filepath.WalkDir(filepath.Join(g, "hooks"), func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(g, p)
		if d.IsDir() {
			out[rel] = nil
		} else if b, err := os.ReadFile(p); err == nil {
			out[rel] = append([]byte{}, b...)
		}
		return nil
	})
	return out
}

func (s *gitStand) zurueck() {
	if s == nil {
		return
	}
	g := filepath.Join(s.root, ".git")
	if fi, err := os.Lstat(g); err != nil || !fi.IsDir() {
		return
	}
	jetzt := gitLesen(s.root)
	gleich := len(jetzt) == len(s.dateien)
	for k, v := range s.dateien {
		w, da := jetzt[k]
		gleich = gleich && da && (v == nil) == (w == nil) && bytes.Equal(v, w)
	}
	if fi, err := os.Lstat(filepath.Join(g, "hooks")); err != nil || !fi.IsDir() { // zum Beispiel durch einen Verweis ersetzt
		gleich = false
	}
	if gleich {
		return
	}
	logf("Agent", "warn", "Ein Befehl wollte Git-Hooks oder Git-Einstellungen ändern, das wurde rückgängig gemacht")
	os.RemoveAll(filepath.Join(g, "hooks"))
	os.RemoveAll(filepath.Join(g, "config"))
	for k, v := range s.dateien {
		if v == nil {
			os.MkdirAll(filepath.Join(g, k), 0o755)
		}
	}
	for k, v := range s.dateien {
		if v != nil {
			os.WriteFile(filepath.Join(g, k), v, 0o755)
		}
	}
}

// Zwischenspeicher der Paketverwaltungen liegen im Schutzraum in einem eigenen Ordner, ihr üblicher Platz ist gesperrt.
func schutzUmgebung(env []string, tmp string) []string {
	aus := map[string]string{"TMPDIR": tmp, "TEMP": tmp, "TMP": tmp, "npm_config_cache": filepath.Join(tmp, "npm"), "YARN_CACHE_FOLDER": filepath.Join(tmp, "yarn"),
		"PIP_CACHE_DIR": filepath.Join(tmp, "pip"), "UV_CACHE_DIR": filepath.Join(tmp, "uv"), "GOCACHE": filepath.Join(tmp, "go-build"),
		"XDG_CACHE_HOME": filepath.Join(tmp, "cache"), "DOTNET_CLI_HOME": filepath.Join(tmp, "dotnet"), "KIZ_SCHUTZRAUM": "1"}
	out := make([]string, 0, len(env)+len(aus))
	for _, e := range env {
		k, _, _ := strings.Cut(e, "=")
		weg := false
		for a := range aus {
			if k == a || runtime.GOOS == "windows" && strings.EqualFold(k, a) {
				weg = true
			}
		}
		// Zugänge zu anderen Programmen, über die ein Befehl aus dem Schutzraum hinauskäme
		switch k {
		case "SSH_AUTH_SOCK", "DBUS_SESSION_BUS_ADDRESS", "DOCKER_HOST", "GPG_AGENT_INFO", "XAUTHORITY":
			weg = true
		}
		if !weg {
			out = append(out, e)
		}
	}
	for k, v := range aus {
		out = append(out, k+"="+v)
	}
	return out
}

// Ordner im Benutzerverzeichnis, in denen Compiler und Laufzeiten liegen. Sie bleiben lesbar, Zugangsdaten nicht.
var werkzeugOrdner = []string{".cargo/bin", ".rustup", ".nvm", ".fnm", ".volta", ".bun/bin", ".deno/bin", ".pyenv", ".rbenv", ".sdkman/candidates", ".asdf",
	".dotnet", ".local/bin", ".local/lib", ".local/share/uv", ".local/share/mise", ".local/share/fnm", ".local/share/pnpm", "go/bin", "go/pkg", "sdk", "miniconda3", "anaconda3",
	"Library/pnpm", "Library/Python", ".gitconfig"}

// lesbareOrdner nennt alles im Benutzerordner, was der Schutzraum lesen darf: Werkzeuge und die Ordner aus PATH.
func lesbareOrdner(home, pfad string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		p = filepath.Clean(p)
		if _, err := os.Stat(p); err != nil || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	for _, d := range werkzeugOrdner {
		add(filepath.Join(home, d))
	}
	for _, d := range filepath.SplitList(pfad) {
		// Nie der Benutzerordner selbst oder etwas darüber
		if r, err := filepath.Rel(home, d); filepath.IsAbs(d) && err == nil && r != "." && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			add(d)
		}
	}
	return out
}

var schutzMuster = regexp.MustCompile(`(?i)read-only file system|permission denied|operation not permitted|access is denied|zugriff verweigert|EACCES|EPERM|EROFS|could not resolve|ENOTFOUND|EAI_AGAIN|temporary failure in name resolution|network is unreachable|no such host|getaddrinfo`)

const errSchutzText = "Der Schutzraum funktioniert auf diesem Rechner nicht, deshalb wurde nichts ausgeführt. "

func schutzFehler(err error) error {
	return errors.New(errSchutzText + err.Error() + " Alternative: unter dem Eingabefeld den YOLO-Modus wählen, dann laufen Befehle direkt auf dem Rechner.")
}
