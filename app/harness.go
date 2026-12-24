package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// Coding-Agent: OpenCode wird mit dem lokalen Modell verbunden und im Projektordner gestartet.

var appDataDir string

func opencodePath() string {
	if appDataDir != "" {
		p := filepath.Join(appDataDir, "bin", exeName("opencode"))
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	if p, err := exec.LookPath("opencode"); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		if ad := os.Getenv("APPDATA"); ad != "" {
			p := filepath.Join(ad, "npm", "opencode.cmd")
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	h, _ := os.UserHomeDir()
	for _, p := range []string{filepath.Join(h, ".opencode", "bin", "opencode"), filepath.Join(h, ".local", "bin", "opencode"), "/opt/homebrew/bin/opencode", "/usr/local/bin/opencode"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

func runQuick(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var c *exec.Cmd
	if runtime.GOOS == "windows" && (strings.HasSuffix(strings.ToLower(name), ".cmd") || name == "npm") {
		c = exec.CommandContext(ctx, "cmd", append([]string{"/c", name}, args...)...)
	} else {
		c = exec.CommandContext(ctx, name, args...)
	}
	hideProc(c)
	b, err := c.CombinedOutput()
	return strings.TrimSpace(string(b)), err
}

func (a *App) apiAgent(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"opencode": false, "npm": false, "lastDir": a.state.Get().LastDir}
	if p := opencodePath(); p != "" {
		out["opencode"] = true
		if v, err := runQuick(8*time.Second, p, "--version"); err == nil && len(v) < 40 {
			out["version"] = v
		}
	}
	if _, err := exec.LookPath("npm"); err == nil {
		out["npm"] = true
	}
	writeJSON(w, 200, out)
}

func (a *App) apiAgentInstall(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		writeJSON(w, 405, map[string]any{"error": "POST erwartet"})
		return
	}
	// Zuerst das fertige Programm direkt laden (kein Node.js nötig), sonst über npm.
	berr := installOpenCodeBinary(a.dataDir)
	if berr == nil {
		writeJSON(w, 200, map[string]any{"ok": true, "how": "direkt"})
		return
	}
	if _, err := exec.LookPath("npm"); err != nil {
		writeJSON(w, 500, map[string]any{"error": "OpenCode ließ sich nicht laden: " + berr.Error()})
		return
	}
	out, err := runQuick(6*time.Minute, "npm", "install", "-g", "opencode-ai@latest")
	if err != nil {
		lines := strings.Split(out, "\n")
		if len(lines) > 6 {
			lines = lines[len(lines)-6:]
		}
		writeJSON(w, 500, map[string]any{"error": "Installation fehlgeschlagen: " + berr.Error() + " / npm: " + strings.Join(lines, " ")})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "how": "npm"})
}

// installOpenCodeBinary macht dasselbe wie das offizielle Installationsskript von OpenCode:
// Version erfragen, das Paket für dieses System aus der npm-Registry laden, das Programm auspacken.
func installOpenCodeBinary(dataDir string) error {
	cl := webClient(15 * time.Second)
	req, _ := http.NewRequest("GET", "https://opencode.ai/update/api/latest/cli/npm", nil)
	req.Header.Set("User-Agent", "KI-Zentrale/"+version)
	resp, err := cl.Do(req)
	if err != nil {
		return fmt.Errorf("opencode.ai nicht erreichbar")
	}
	var meta struct {
		Version string `json:"version"`
		Package string `json:"package"`
	}
	err = json.NewDecoder(resp.Body).Decode(&meta)
	resp.Body.Close()
	if err != nil || meta.Version == "" || meta.Package == "" || !regexp.MustCompile(`^@[a-z0-9-]+/cli$`).MatchString(meta.Package) || !regexp.MustCompile(`^[0-9A-Za-z.+-]+$`).MatchString(meta.Version) {
		return fmt.Errorf("unerwartete Versionsangabe von opencode.ai")
	}
	osName := map[string]string{"windows": "windows", "darwin": "darwin", "linux": "linux"}[runtime.GOOS]
	arch := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	if osName == "" || arch == "" {
		return fmt.Errorf("für dieses System gibt es kein fertiges OpenCode")
	}
	target := osName + "-" + arch
	scope := strings.TrimSuffix(meta.Package, "/cli")
	return installNPM(cl, "https://registry.npmjs.org", scope+"/cli-"+target, meta.Version, filepath.Join(dataDir, "bin"))
}

// installNPM lädt ein Paket aus der npm-Registry, prüft es gegen deren Prüfsumme und packt erst dann OpenCode aus.
func installNPM(cl *http.Client, registry, pkg, ver, dir string) error {
	resp, err := cl.Get(registry + "/" + pkg + "/" + ver)
	if err != nil {
		return fmt.Errorf("npm-Registry nicht erreichbar")
	}
	var info struct {
		Dist struct {
			Tarball   string `json:"tarball"`
			Integrity string `json:"integrity"`
		} `json:"dist"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&info)
	resp.Body.Close()
	if resp.StatusCode != 200 || err != nil || !strings.HasPrefix(info.Dist.Tarball, registry+"/") {
		return fmt.Errorf("Paket %s %s nicht gefunden (%d)", pkg, ver, resp.StatusCode)
	}
	dl := *cl
	dl.Timeout = 10 * time.Minute
	resp, err = dl.Get(info.Dist.Tarball)
	if err != nil {
		return fmt.Errorf("Download fehlgeschlagen")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("Paket %s nicht gefunden (%d)", pkg, resp.StatusCode)
	}
	os.MkdirAll(dir, 0o755)
	pack, err := os.CreateTemp(dir, "opencode-*.tgz")
	if err != nil {
		return err
	}
	defer os.Remove(pack.Name())
	defer pack.Close()
	if _, err := io.Copy(pack, resp.Body); err != nil {
		return fmt.Errorf("Download abgebrochen")
	}
	if err := pruefeNPM(pack.Name(), info.Dist.Integrity); err != nil {
		return fmt.Errorf("OpenCode: %v", err)
	}
	if _, err := pack.Seek(0, io.SeekStart); err != nil {
		return err
	}
	gz, err := gzip.NewReader(pack)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	want := "package/bin/" + exeName("opencode")
	for {
		h, err := tr.Next()
		if err != nil {
			return fmt.Errorf("Programm nicht im Paket gefunden")
		}
		if h.Name != want {
			continue
		}
		tmp := filepath.Join(dir, exeName("opencode")+".neu")
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return err
		}
		if _, err := io.Copy(f, tr); err != nil {
			f.Close()
			return err
		}
		f.Close()
		dst := filepath.Join(dir, exeName("opencode"))
		os.Remove(dst)
		return os.Rename(tmp, dst)
	}
}

func (a *App) apiAgentLaunch(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Folder string `json:"folder"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	folder := strings.TrimSpace(strings.Trim(req.Folder, `"' `))
	if strings.HasPrefix(folder, "~") {
		h, _ := os.UserHomeDir()
		folder = filepath.Join(h, strings.TrimPrefix(folder, "~"))
	}
	fi, err := os.Stat(folder)
	if err != nil || !fi.IsDir() {
		writeJSON(w, 400, map[string]any{"error": "Diesen Ordner gibt es nicht."})
		return
	}
	if strings.ContainsAny(folder, "\"\n\r%") {
		writeJSON(w, 400, map[string]any{"error": "Der Ordnername enthält Zeichen, die nicht gehen (\" oder %)."})
		return
	}
	alias, label, ctx, ok := a.srv.Ready()
	if !ok {
		writeJSON(w, 400, map[string]any{"error": "Starte zuerst ein Modell unter „Modelle“."})
		return
	}
	oc := opencodePath()
	if oc == "" {
		writeJSON(w, 400, map[string]any{"error": "OpenCode ist nicht installiert."})
		return
	}
	cfgPath := filepath.Join(a.dataDir, "opencode.json")
	cfg := map[string]any{
		"$schema": "https://opencode.ai/config.json",
		"model":   "kizentrale/" + alias,
		"provider": map[string]any{
			"kizentrale": map[string]any{
				"npm":     "@ai-sdk/openai-compatible",
				"name":    "KI-Zentrale (lokal)",
				"options": map[string]any{"baseURL": fmt.Sprintf("http://127.0.0.1:%d/v1", a.port), "apiKey": "lokal"},
				"models": map[string]any{
					alias: map[string]any{"name": label + " (lokal)", "tool_call": true, "limit": map[string]any{"context": ctx, "output": 16384}},
				},
			},
		},
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(cfgPath, b, 0o644); err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	if err := openTerminal(folder, oc, cfgPath); err != nil {
		writeJSON(w, 500, map[string]any{"error": "Terminal ließ sich nicht öffnen: " + err.Error()})
		return
	}
	a.state.Update(func(s *State) { s.LastDir = folder })
	writeJSON(w, 200, map[string]any{"ok": true, "config": cfgPath})
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func openTerminal(folder, oc, cfg string) error {
	switch runtime.GOOS {
	case "windows":
		return openTerminalWindows(folder, oc, cfg)
	case "darwin":
		sh := "cd " + shQuote(folder) + " && OPENCODE_CONFIG=" + shQuote(cfg) + " " + shQuote(oc)
		as := strings.ReplaceAll(strings.ReplaceAll(sh, `\`, `\\`), `"`, `\"`)
		return exec.Command("osascript", "-e", `tell application "Terminal" to do script "`+as+`"`, "-e", `tell application "Terminal" to activate`).Start()
	}
	script := `cd "$0" && OPENCODE_CONFIG="$1" "$2"; exec "${SHELL:-sh}"`
	tries := [][]string{
		{"x-terminal-emulator", "-e", "sh", "-c", script, folder, cfg, oc},
		{"gnome-terminal", "--", "sh", "-c", script, folder, cfg, oc},
		{"konsole", "-e", "sh", "-c", script, folder, cfg, oc},
		{"xfce4-terminal", "-x", "sh", "-c", script, folder, cfg, oc},
		{"xterm", "-e", "sh", "-c", script, folder, cfg, oc},
	}
	for _, t := range tries {
		if p, err := exec.LookPath(t[0]); err == nil {
			c := exec.Command(p, t[1:]...)
			c.Dir = folder
			return c.Start()
		}
	}
	return errors.New("kein Terminal gefunden. Starte selbst im Projektordner: OPENCODE_CONFIG=" + cfg + " opencode")
}
