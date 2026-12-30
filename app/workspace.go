package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Werkzeuge des eingebauten Coding-Agents. Jeder Zugriff bleibt im geöffneten Projektordner.

type Workspace struct {
	mu      sync.Mutex
	backups map[string]*backup // Originalinhalt vor der ersten Änderung, für „Rückgängig“
	schutz  func() (yolo, netz bool)
}

type backup struct {
	existed bool
	data    []byte
}

var skipDirs = map[string]bool{".git": true, "node_modules": true, ".venv": true, "venv": true, "__pycache__": true,
	".idea": true, ".vs": true, "dist": true, "build": true, "target": true, ".next": true, ".gradle": true, "bin": false, "obj": true}

const (
	maxRead   = 160 << 10
	maxOutput = 32 << 10
)

func NewWorkspace() *Workspace { return &Workspace{backups: map[string]*backup{}} }

// resolve macht aus einem Pfad des Modells einen absoluten Pfad im Projekt und lehnt alles außerhalb ab.
func resolve(root, p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" || p == "." || p == "/" {
		return root, nil
	}
	p = filepath.FromSlash(p)
	var abs string
	if filepath.IsAbs(p) {
		abs = filepath.Clean(p)
	} else {
		abs = filepath.Join(root, p)
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s liegt außerhalb des Projektordners", p)
	}
	// Symlinks, die nach draußen zeigen, ablehnen
	check := abs
	for {
		if _, err := os.Lstat(check); err == nil {
			break
		}
		parent := filepath.Dir(check)
		if parent == check {
			break
		}
		check = parent
	}
	if real, err := filepath.EvalSymlinks(check); err == nil {
		rr, _ := filepath.EvalSymlinks(root)
		if rr == "" {
			rr = root
		}
		if r2, err := filepath.Rel(rr, real); err != nil || r2 == ".." || strings.HasPrefix(r2, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("%s zeigt über einen Link aus dem Projektordner hinaus", p)
		}
	}
	return abs, nil
}

func relTo(root, abs string) string {
	r, err := filepath.Rel(root, abs)
	if err != nil {
		return abs
	}
	return filepath.ToSlash(r)
}

func argStr(a map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := a[k]; ok && v != nil {
			switch t := v.(type) {
			case string:
				return t
			case float64:
				return fmt.Sprint(int(t))
			default:
				return fmt.Sprint(t)
			}
		}
	}
	return ""
}

func argInt(a map[string]any, def int, keys ...string) int {
	s := argStr(a, keys...)
	if s == "" {
		return def
	}
	var n int
	if _, err := fmt.Sscan(s, &n); err != nil {
		return def
	}
	return n
}

func argBool(a map[string]any, keys ...string) bool {
	for _, k := range keys {
		if v, ok := a[k].(bool); ok {
			return v
		}
		if s, ok := a[k].(string); ok {
			return s == "true" || s == "1"
		}
	}
	return false
}

func isBinary(b []byte) bool {
	n := len(b)
	if n > 8000 {
		n = 8000
	}
	return bytes.IndexByte(b[:n], 0) >= 0
}

type ToolResult struct {
	OK     bool           `json:"ok"`
	Result string         `json:"result"`
	Meta   map[string]any `json:"meta,omitempty"`
}

func (ws *Workspace) Run(root, tool string, args map[string]any) ToolResult {
	var res string
	var meta map[string]any
	var err error
	switch tool {
	case "list_files":
		res, err = ws.listFiles(root, argStr(args, "path"), argInt(args, 2, "depth"))
	case "read_file":
		res, meta, err = ws.readFile(root, argStr(args, "path"), argInt(args, 1, "start_line", "offset"), argInt(args, 0, "end_line"))
	case "write_file":
		res, meta, err = ws.writeFile(root, argStr(args, "path"), argStr(args, "content"))
	case "edit_file":
		res, meta, err = ws.editFile(root, argStr(args, "path"), argStr(args, "old_text", "old_string", "old"), argStr(args, "new_text", "new_string", "new"), argBool(args, "replace_all"))
	case "search":
		res, err = ws.search(root, argStr(args, "pattern", "query"), argStr(args, "path"), argBool(args, "regex"))
	case "run_command":
		res, meta, err = ws.runCommand(root, argStr(args, "command", "cmd"), argInt(args, 120, "timeout_s", "timeout"))
	default:
		err = fmt.Errorf("unbekanntes Werkzeug %q", tool)
	}
	if err != nil {
		return ToolResult{OK: false, Result: "Fehler: " + err.Error(), Meta: meta}
	}
	return ToolResult{OK: true, Result: res, Meta: meta}
}

func (ws *Workspace) listFiles(root, p string, depth int) (string, error) {
	dir, err := resolve(root, p)
	if err != nil {
		return "", err
	}
	if depth < 1 {
		depth = 1
	}
	if depth > 4 {
		depth = 4
	}
	fi, err := os.Stat(dir)
	if err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%s ist kein Ordner", p)
	}
	var lines []string
	count, hidden := 0, 0
	var walk func(d string, lvl int)
	walk = func(d string, lvl int) {
		ents, err := os.ReadDir(d)
		if err != nil {
			return
		}
		sort.Slice(ents, func(i, j int) bool {
			if ents[i].IsDir() != ents[j].IsDir() {
				return ents[i].IsDir()
			}
			return strings.ToLower(ents[i].Name()) < strings.ToLower(ents[j].Name())
		})
		for _, e := range ents {
			if count >= 400 {
				hidden++
				continue
			}
			ind := strings.Repeat("  ", lvl)
			if e.IsDir() {
				if skipDirs[e.Name()] {
					lines = append(lines, ind+e.Name()+"/ (übersprungen)")
					count++
					continue
				}
				lines = append(lines, ind+e.Name()+"/")
				count++
				if lvl+1 < depth {
					walk(filepath.Join(d, e.Name()), lvl+1)
				}
			} else {
				size := ""
				if info, err := e.Info(); err == nil {
					size = fmt.Sprintf(" (%s)", humanSize(info.Size()))
				}
				lines = append(lines, ind+e.Name()+size)
				count++
			}
		}
	}
	walk(dir, 0)
	head := relTo(root, dir)
	if head == "." {
		head = "Projektordner"
	}
	out := head + ":\n" + strings.Join(lines, "\n")
	if len(lines) == 0 {
		out += "(leer)"
	}
	if hidden > 0 {
		out += fmt.Sprintf("\n… und %d weitere Einträge", hidden)
	}
	return out, nil
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}

func (ws *Workspace) readFile(root, p string, start, end int) (string, map[string]any, error) {
	abs, err := resolve(root, p)
	if err != nil {
		return "", nil, err
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", nil, fmt.Errorf("%s gibt es nicht", p)
		}
		return "", nil, err
	}
	if isBinary(b) {
		return "", nil, fmt.Errorf("%s ist eine Binärdatei (%s)", p, humanSize(int64(len(b))))
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	total := len(lines)
	if start < 1 {
		start = 1
	}
	if end <= 0 || end > total {
		end = total
	}
	if start > total {
		return "", nil, fmt.Errorf("%s hat nur %d Zeilen", p, total)
	}
	var sb strings.Builder
	truncated := false
	for i := start; i <= end; i++ {
		l := lines[i-1]
		if sb.Len()+len(l) > maxRead {
			truncated = true
			end = i - 1
			break
		}
		fmt.Fprintf(&sb, "%5d│ %s\n", i, l)
	}
	hdr := fmt.Sprintf("%s (%d Zeilen", relTo(root, abs), total)
	if start > 1 || end < total {
		hdr += fmt.Sprintf(", gezeigt %d–%d", start, end)
	}
	hdr += "):\n"
	out := hdr + sb.String()
	if truncated {
		out += fmt.Sprintf("… gekürzt. Lies weiter mit start_line=%d.\n", end+1)
	}
	return out, map[string]any{"path": relTo(root, abs), "lines": total}, nil
}

func (ws *Workspace) remember(abs string) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	if _, ok := ws.backups[abs]; ok {
		return
	}
	b, err := os.ReadFile(abs)
	ws.backups[abs] = &backup{existed: err == nil, data: b}
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func (ws *Workspace) writeFile(root, p, content string) (string, map[string]any, error) {
	if p == "" {
		return "", nil, errors.New("path fehlt")
	}
	abs, err := resolve(root, p)
	if err != nil {
		return "", nil, err
	}
	if fi, err := os.Stat(abs); err == nil && fi.IsDir() {
		return "", nil, fmt.Errorf("%s ist ein Ordner", p)
	}
	old, oerr := os.ReadFile(abs)
	if oerr == nil && strings.Contains(string(old), "\r\n") && !strings.Contains(content, "\r\n") {
		content = strings.ReplaceAll(content, "\n", "\r\n")
	}
	ws.remember(abs)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return "", nil, err
	}
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		return "", nil, err
	}
	n := strings.Count(content, "\n") + 1
	verb := "geändert"
	if oerr != nil {
		verb = "angelegt"
	}
	meta := map[string]any{"path": relTo(root, abs), "before": clip(strings.ReplaceAll(string(old), "\r\n", "\n"), 60000), "after": clip(strings.ReplaceAll(content, "\r\n", "\n"), 60000), "created": oerr != nil}
	return fmt.Sprintf("%s %s (%d Zeilen).", relTo(root, abs), verb, n), meta, nil
}

func (ws *Workspace) editFile(root, p, oldT, newT string, all bool) (string, map[string]any, error) {
	abs, err := resolve(root, p)
	if err != nil {
		return "", nil, err
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return "", nil, fmt.Errorf("%s gibt es nicht. Neue Dateien mit write_file anlegen", p)
	}
	if oldT == "" {
		return "", nil, errors.New("old_text ist leer")
	}
	crlf := strings.Contains(string(b), "\r\n")
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	oldN := strings.ReplaceAll(oldT, "\r\n", "\n")
	newN := strings.ReplaceAll(newT, "\r\n", "\n")
	n := strings.Count(text, oldN)
	if n == 0 {
		// Zeilennummern aus read_file mitkopiert? Dann ohne sie versuchen.
		stripped := regexp.MustCompile(`(?m)^\s*\d+│ ?`).ReplaceAllString(oldN, "")
		if stripped != oldN && strings.Count(text, stripped) > 0 {
			oldN = stripped
			newN = regexp.MustCompile(`(?m)^\s*\d+│ ?`).ReplaceAllString(newN, "")
			n = strings.Count(text, oldN)
		}
	}
	if n == 0 {
		return "", nil, fmt.Errorf("old_text kommt in %s nicht vor. Lies die Datei erneut und kopiere den Text genau, mit allen Leerzeichen", p)
	}
	if n > 1 && !all {
		return "", nil, fmt.Errorf("old_text kommt %d-mal vor. Nimm mehr umgebenden Text, damit die Stelle eindeutig ist, oder setze replace_all", n)
	}
	var out string
	if all {
		out = strings.ReplaceAll(text, oldN, newN)
	} else {
		out = strings.Replace(text, oldN, newN, 1)
	}
	ws.remember(abs)
	w := out
	if crlf {
		w = strings.ReplaceAll(out, "\n", "\r\n")
	}
	if err := os.WriteFile(abs, []byte(w), 0o644); err != nil {
		return "", nil, err
	}
	meta := map[string]any{"path": relTo(root, abs), "before": clip(text, 60000), "after": clip(out, 60000)}
	return fmt.Sprintf("%s geändert (%d Stelle%s).", relTo(root, abs), n, map[bool]string{true: "n", false: ""}[n > 1]), meta, nil
}

func (ws *Workspace) search(root, pattern, p string, isRe bool) (string, error) {
	if pattern == "" {
		return "", errors.New("pattern fehlt")
	}
	dir, err := resolve(root, p)
	if err != nil {
		return "", err
	}
	var re *regexp.Regexp
	if isRe {
		re, err = regexp.Compile("(?i)" + pattern)
		if err != nil {
			return "", fmt.Errorf("ungültiger regulärer Ausdruck: %v", err)
		}
	}
	low := strings.ToLower(pattern)
	var hits []string
	files := 0
	filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != dir && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if len(hits) >= 120 {
			return filepath.SkipAll
		}
		info, err := d.Info()
		if err != nil || info.Size() > 2<<20 {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()
		head := make([]byte, 4096)
		n, _ := f.Read(head)
		if isBinary(head[:n]) {
			return nil
		}
		f.Seek(0, 0)
		files++
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		ln := 0
		for sc.Scan() {
			ln++
			t := sc.Text()
			ok := false
			if re != nil {
				ok = re.MatchString(t)
			} else {
				ok = strings.Contains(strings.ToLower(t), low)
			}
			if ok {
				if len(t) > 220 {
					t = t[:220] + "…"
				}
				hits = append(hits, fmt.Sprintf("%s:%d: %s", relTo(root, path), ln, strings.TrimSpace(t)))
				if len(hits) >= 120 {
					break
				}
			}
		}
		return nil
	})
	if len(hits) == 0 {
		return fmt.Sprintf("Keine Treffer für %q (%d Dateien durchsucht).", pattern, files), nil
	}
	out := strings.Join(hits, "\n")
	if len(hits) >= 120 {
		out += "\n… mehr als 120 Treffer, Suche genauer eingrenzen."
	}
	return out, nil
}

// Umgebungsvariablen, die nach Zugangsdaten aussehen, bekommt der Agent nicht zu sehen.
// Alles andere bleibt, sonst finden Compiler und Paketverwaltungen ihre Pfade nicht.
var geheimName = regexp.MustCompile(`(?i)(^|_)(token|secrets?|passwo?r?d|passphrase|pat|credentials?|creds|cookie|dsn|apikey|(api|access|private|secret|signing|encryption|account|storage|master|auth|service|deploy)_?key(_id|_base64|_b64)?)(_|$)|connection_?string|database_url|(token|secret|password|apikey)$`)
var geheimWert = regexp.MustCompile(`^(gh[pousr]_|github_pat_|glpat-|sk-|sk_live_|xox[abprs]-|hf_|AKIA|AIza|eyJ[A-Za-z0-9_-]{10,}\.)|-----BEGIN |://[^/\s:@]*:[^/\s@]+@`)

func agentEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, e := range env {
		i := strings.IndexByte(e, '=')
		if i > 0 && (geheimName.MatchString(e[:i]) || geheimWert.MatchString(e[i+1:])) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func (ws *Workspace) runCommand(root, command string, timeout int) (string, map[string]any, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return "", nil, errors.New("command fehlt")
	}
	if timeout < 5 {
		timeout = 5
	}
	if timeout > 900 {
		timeout = 900
	}
	env := append(agentEnv(os.Environ()), "KIZ_AGENT=1", "PYTHONIOENCODING=utf-8", "PYTHONUTF8=1", "NO_COLOR=1", "CI=1")
	yolo, netz := false, false
	if ws.schutz != nil {
		yolo, netz = ws.schutz()
	}
	var l *schutzLauf
	if yolo {
		c := shellCmd(command)
		c.Dir, c.Env = root, env
		l = &schutzLauf{cmd: c}
	} else {
		if err := schutzGeht(); err != nil {
			return "", map[string]any{"schutz": "fehlt"}, schutzFehler(err)
		}
		var err error
		if l, err = schutzStart(root, command, netz, env); err != nil {
			return "", map[string]any{"schutz": "fehlt"}, schutzFehler(err)
		}
		if netz || !schutzNetz { // der Befehl kann 127.0.0.1 erreichen
			schutzOffen.Add(1)
			defer schutzOffen.Add(-1)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout)*time.Second)
	defer cancel()
	t0 := time.Now()
	raw, timedOut, werr, err := laufen(ctx, l)
	if err != nil {
		return "", nil, err
	}
	code := 0
	if l.cmd.ProcessState != nil {
		code = l.cmd.ProcessState.ExitCode()
	}
	out := decodeOutput(raw)
	out = ansiRe.ReplaceAllString(out, "")
	if len(out) > maxOutput {
		out = out[:maxOutput/4] + fmt.Sprintf("\n… %d Zeichen ausgelassen …\n", len(out)-maxOutput) + out[len(out)-maxOutput*3/4:]
	}
	secs := time.Since(t0).Seconds()
	status := fmt.Sprintf("Exit-Code %d nach %.1f s", code, secs)
	if timedOut {
		status = fmt.Sprintf("Abgebrochen nach %d s (Zeitlimit)", timeout)
	} else if werr != nil && code == 0 {
		status = "Fehler: " + werr.Error()
	}
	if strings.TrimSpace(out) == "" {
		out = "(keine Ausgabe)"
	}
	if !yolo && code != 0 && schutzMuster.MatchString(out) {
		out += "\n[Schutzraum: Schreiben geht nur im Projektordner" + map[bool]string{true: ", Internet ist gesperrt", false: ""}[schutzNetz && !netz] +
			". Liegt der Fehler daran, nicht umgehen, sondern dem Nutzer sagen, was gebraucht wird. Er kann das unter dem Eingabefeld umstellen.]"
	}
	return status + "\n" + out, map[string]any{"code": code, "seconds": round2(secs), "timedOut": timedOut, "schutz": map[bool]string{true: "yolo", false: "an"}[yolo]}, nil
}

// laufen startet einen vorbereiteten Befehl, wartet auf sein Ende und räumt auf.
func laufen(ctx context.Context, l *schutzLauf) (out []byte, timedOut bool, werr, err error) {
	c := l.cmd
	if l.aufraeumen != nil {
		defer l.aufraeumen()
	}
	var buf bytes.Buffer
	out1 := &capWriter{b: &buf, max: 4 << 20} // ein gemeinsamer Schreiber, sonst kommen sich Ausgabe und Fehler in die Quere
	c.Stdout, c.Stderr = out1, out1
	c.WaitDelay = 3 * time.Second // ein zurückgelassener Hintergrundprozess hält die Ausgabe sonst ewig offen
	prepTree(c)
	if err := c.Start(); err != nil {
		return nil, false, nil, err
	}
	if l.gestartet != nil {
		if err := l.gestartet(); err != nil {
			c.Process.Kill()
			c.Wait()
			return nil, false, nil, err
		}
	}
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case werr = <-done:
	case <-ctx.Done():
		timedOut = true
		killTree(c)
		werr = <-done
	}
	if errors.Is(werr, exec.ErrWaitDelay) {
		werr = nil
	}
	return out1.Bytes(), timedOut, werr, nil
}

type capWriter struct {
	mu  sync.Mutex
	b   *bytes.Buffer
	max int
}

func (w *capWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.b.Len() < w.max {
		w.b.Write(p)
	}
	return len(p), nil
}

func (w *capWriter) Bytes() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]byte{}, w.b.Bytes()...)
}

// decodeOutput macht aus der Ausgabe gültiges UTF-8 (cmd.exe schreibt oft in Codepage 850).
func decodeOutput(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	for _, c := range b {
		if c < 0x80 {
			sb.WriteByte(c)
		} else {
			sb.WriteRune(cp850[c-0x80])
		}
	}
	return sb.String()
}

var cp850 = []rune("ÇüéâäàåçêëèïîìÄÅÉæÆôöòûùÿÖÜø£Ø×ƒáíóúñÑªº¿®¬½¼¡«»░▒▓│┤ÁÂÀ©╣║╗╝¢¥┐└┴┬├─┼ãÃ╚╔╩╦╠═╬¤ðÐÊËÈıÍÎÏ┘┌█▄¦Ì▀ÓßÔÒõÕµþÞÚÛÙýÝ¯´­±‗¾¶§÷¸°¨·¹³²■ ")

func shellCmd(command string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return winShell(command)
	}
	sh := "/bin/sh"
	if p, err := exec.LookPath("bash"); err == nil {
		sh = p
	}
	return exec.Command(sh, "-c", command)
}

// Undo stellt alle vom Agent geänderten Dateien (oder eine) wieder her.
func (ws *Workspace) Undo(root, p string) ([]string, error) {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	var done []string
	for abs, bk := range ws.backups {
		if r, err := filepath.Rel(root, abs); err != nil || strings.HasPrefix(r, "..") {
			continue
		}
		if p != "" && relTo(root, abs) != filepath.ToSlash(p) {
			continue
		}
		var err error
		if bk.existed {
			err = os.WriteFile(abs, bk.data, 0o644)
		} else {
			err = os.Remove(abs)
		}
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			delete(ws.backups, abs)
			done = append(done, relTo(root, abs))
		}
	}
	sort.Strings(done)
	return done, nil
}

func (ws *Workspace) Changed(root string) []string {
	ws.mu.Lock()
	defer ws.mu.Unlock()
	var out []string
	for abs := range ws.backups {
		if r, err := filepath.Rel(root, abs); err == nil && !strings.HasPrefix(r, "..") {
			out = append(out, relTo(root, abs))
		}
	}
	sort.Strings(out)
	return out
}

// ---------- HTTP ----------

func (a *App) wsRootOK(root string) bool {
	for _, d := range a.state.Get().Recent {
		if d == root {
			return true
		}
	}
	return false
}

var errNoAgentHere = "Auf dem Handy arbeitet der Coding-Agent nicht. Verbinde dich unter „Mehr“ mit deinem PC, dann läuft er dort."

func (a *App) apiWsOpen(w http.ResponseWriter, r *http.Request) {
	if platformName() == "android" {
		writeJSON(w, 400, map[string]any{"error": errNoAgentHere})
		return
	}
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
	if folder == "" {
		writeJSON(w, 400, map[string]any{"error": "Gib einen Ordner an."})
		return
	}
	abs, err := filepath.Abs(folder)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": "Ungültiger Ordner."})
		return
	}
	fi, err := os.Stat(abs)
	if err != nil || !fi.IsDir() {
		writeJSON(w, 400, map[string]any{"error": "Diesen Ordner gibt es nicht: " + abs})
		return
	}
	if isTooBroad(abs) {
		writeJSON(w, 400, map[string]any{"error": "Wähle einen Projektordner, nicht ein ganzes Laufwerk oder deinen Benutzerordner."})
		return
	}
	if isRemote(r) && !a.wsRootOK(abs) {
		writeJSON(w, 403, map[string]any{"error": "Von hier aus gehen nur Ordner, die am PC schon einmal geöffnet waren."})
		return
	}
	a.state.Update(func(s *State) {
		s.LastDir = abs
		rec := []string{abs}
		for _, d := range s.Recent {
			if d != abs && len(rec) < 8 {
				rec = append(rec, d)
			}
		}
		s.Recent = rec
	})
	tree, _ := a.ws.listFiles(abs, "", 1)
	_, gerr := os.Stat(filepath.Join(abs, ".git"))
	writeJSON(w, 200, map[string]any{"root": abs, "name": filepath.Base(abs), "tree": tree, "git": gerr == nil, "changed": a.ws.Changed(abs)})
}

func isTooBroad(abs string) bool {
	h, _ := os.UserHomeDir()
	clean := filepath.Clean(abs)
	if clean == filepath.Clean(h) || clean == filepath.VolumeName(clean)+string(filepath.Separator) || clean == "/" {
		return true
	}
	return false
}

func (a *App) apiWsTool(w http.ResponseWriter, r *http.Request) {
	if platformName() == "android" {
		writeJSON(w, 400, map[string]any{"error": errNoAgentHere})
		return
	}
	var req struct {
		Root string         `json:"root"`
		Tool string         `json:"tool"`
		Args map[string]any `json:"args"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !a.wsRootOK(req.Root) {
		writeJSON(w, 400, map[string]any{"error": "Öffne den Projektordner zuerst."})
		return
	}
	if req.Args == nil {
		req.Args = map[string]any{}
	}
	if isRemote(r) && req.Tool == "run_command" {
		if ok, why := a.fern.Ask(r.Context(), a.deviceNameOf(r), req.Root, argStr(req.Args, "command", "cmd"), askTTL); !ok {
			writeJSON(w, 200, ToolResult{OK: false, Result: "Nicht ausgeführt: " + why})
			return
		}
	}
	writeJSON(w, 200, a.ws.Run(req.Root, req.Tool, req.Args))
}

func (a *App) apiWsUndo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Root string `json:"root"`
		Path string `json:"path"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !a.wsRootOK(req.Root) {
		writeJSON(w, 400, map[string]any{"error": "Unbekannter Projektordner."})
		return
	}
	done, err := a.ws.Undo(req.Root, req.Path)
	if err != nil {
		writeJSON(w, 500, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"restored": done, "changed": a.ws.Changed(req.Root)})
}

// apiPickFolder öffnet den Ordner-Dialog des Systems.
func (a *App) apiPickFolder(w http.ResponseWriter, r *http.Request) {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		ps := `[Console]::OutputEncoding=[Text.Encoding]::UTF8;Add-Type -AssemblyName System.Windows.Forms;$f=New-Object System.Windows.Forms.FolderBrowserDialog;$f.Description='Projektordner für den KI-Agent';$f.ShowNewFolderButton=$true;$o=New-Object System.Windows.Forms.Form -Property @{TopMost=$true};if($f.ShowDialog($o) -eq 'OK'){$f.SelectedPath}`
		c = exec.Command("powershell", "-NoProfile", "-STA", "-Command", ps)
		hideProc(c)
	case "darwin":
		c = exec.Command("osascript", "-e", `POSIX path of (choose folder with prompt "Projektordner für den KI-Agent")`)
	case "android":
		writeJSON(w, 400, map[string]any{"error": "Auf dem Handy gibt es keinen Ordner-Dialog."})
		return
	default:
		if p, err := exec.LookPath("zenity"); err == nil {
			c = exec.Command(p, "--file-selection", "--directory", "--title=Projektordner für den KI-Agent")
		} else if p, err := exec.LookPath("kdialog"); err == nil {
			c = exec.Command(p, "--getexistingdirectory", ".")
		} else {
			writeJSON(w, 400, map[string]any{"error": "Kein Ordner-Dialog gefunden. Gib den Pfad ein."})
			return
		}
	}
	out, err := c.Output()
	p := strings.TrimSpace(string(out))
	if err != nil || p == "" {
		writeJSON(w, 200, map[string]any{"cancel": true})
		return
	}
	writeJSON(w, 200, map[string]any{"folder": strings.TrimRight(p, `/\`)})
}
