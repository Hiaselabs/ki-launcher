package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestWorkspaceTools(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "geheim.txt"), []byte("geheim"), 0o644)
	os.Symlink(outside, filepath.Join(root, "link"))
	ws := NewWorkspace()
	ws.schutz = func() (bool, bool) { return true, false } // Schutzraum hat eigene Tests

	// Ausbruchsversuche
	for _, p := range []string{"../x", "/etc/passwd", filepath.Join(outside, "geheim.txt"), "link/geheim.txt", "a/../../x"} {
		if r := ws.Run(root, "read_file", map[string]any{"path": p}); r.OK {
			t.Fatalf("Ausbruch über %q möglich: %s", p, r.Result)
		}
		if r := ws.Run(root, "write_file", map[string]any{"path": p, "content": "x"}); r.OK {
			t.Fatalf("Schreiben über %q möglich", p)
		}
	}

	// Anlegen, lesen, ändern
	r := ws.Run(root, "write_file", map[string]any{"path": "src/rechner.py", "content": "def plus(a, b):\n    return a - b\n"})
	if !r.OK || !strings.Contains(r.Result, "angelegt") {
		t.Fatal(r.Result)
	}
	r = ws.Run(root, "read_file", map[string]any{"path": "src/rechner.py"})
	if !strings.Contains(r.Result, "2│     return a - b") {
		t.Fatal(r.Result)
	}
	r = ws.Run(root, "edit_file", map[string]any{"path": "src/rechner.py", "old_text": "return a - b", "new_text": "return a + b"})
	if !r.OK {
		t.Fatal(r.Result)
	}
	// mitkopierte Zeilennummern werden toleriert
	r = ws.Run(root, "edit_file", map[string]any{"path": "src/rechner.py", "old_text": "    2│     return a + b", "new_text": "    2│     return b + a"})
	if !r.OK {
		t.Fatal("Zeilennummern:", r.Result)
	}
	b, _ := os.ReadFile(filepath.Join(root, "src/rechner.py"))
	if !strings.Contains(string(b), "return b + a") {
		t.Fatal(string(b))
	}
	r = ws.Run(root, "edit_file", map[string]any{"path": "src/rechner.py", "old_text": "gibtsnicht", "new_text": "x"})
	if r.OK {
		t.Fatal("fehlender Text muss Fehler geben")
	}
	r = ws.Run(root, "search", map[string]any{"pattern": "def plus"})
	if !strings.Contains(r.Result, "src/rechner.py:1:") {
		t.Fatal(r.Result)
	}
	r = ws.Run(root, "list_files", map[string]any{"depth": 2})
	if !strings.Contains(r.Result, "src/") || !strings.Contains(r.Result, "rechner.py") {
		t.Fatal(r.Result)
	}

	// Rückgängig: Datei war neu, also verschwindet sie wieder
	done, _ := ws.Undo(root, "")
	if len(done) != 1 {
		t.Fatal(done)
	}
	if _, err := os.Stat(filepath.Join(root, "src/rechner.py")); err == nil {
		t.Fatal("Undo hat neue Datei nicht entfernt")
	}

	// Befehle
	r = ws.Run(root, "run_command", map[string]any{"command": "echo hallo && exit 3"})
	if !strings.Contains(r.Result, "hallo") || !strings.Contains(r.Result, "Exit-Code 3") {
		t.Fatal(r.Result)
	}
	t0 := time.Now()
	r = ws.Run(root, "run_command", map[string]any{"command": "sleep 30 & sleep 30; echo nie", "timeout_s": 5})
	if !strings.Contains(r.Result, "Abgebrochen") || time.Since(t0) > 9*time.Second {
		t.Fatal("Zeitlimit:", r.Result, time.Since(t0))
	}
}

func TestTooBroad(t *testing.T) {
	h, _ := os.UserHomeDir()
	if !isTooBroad(h) || !isTooBroad("/") || isTooBroad(filepath.Join(h, "projekt")) {
		t.Fatal("isTooBroad")
	}
}

func TestDecodeCP850(t *testing.T) {
	if got := decodeOutput([]byte{'G', 0x94, 0x81, 0xE1}); got != "Göüß" {
		t.Fatal(got)
	}
}

// Ausgabe und Fehlerausgabe kommen gleichzeitig. Mit „go test -race“ fällt auf, wenn beide denselben Puffer ungeschützt füllen.
func TestRunCommandBothStreams(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("braucht sh")
	}
	ws := NewWorkspace()
	ws.schutz = func() (bool, bool) { return true, false } // Schutzraum hat eigene Tests
	out, _, err := ws.runCommand(t.TempDir(), "(i=0; while [ $i -lt 400 ]; do echo aus-$i; i=$((i+1)); done) & (i=0; while [ $i -lt 400 ]; do echo fehler-$i >&2; i=$((i+1)); done); wait", 20)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out, "aus-") + strings.Count(out, "fehler-"); n != 800 {
		t.Fatalf("%d von 800 Zeilen angekommen", n)
	}
}

func TestAgentEnvHidesSecrets(t *testing.T) {
	bleibt := []string{"PATH=/usr/bin", "HOME=/home/x", "GOPATH=/go", "JAVA_HOME=/jdk", "ANDROID_HOME=/sdk", "APPDATA=C:\\x", "SESSIONNAME=Console", "KEYBOARD=de", "AUTHOR=ich", "=C:=C:\\x", "XDG_SESSION_TYPE=x11", "HTTPS_PROXY=http://proxy:8080"}
	weg := []string{"GITHUB_TOKEN=a", "OPENAI_API_KEY=a", "AWS_SECRET_ACCESS_KEY=a", "AWS_ACCESS_KEY_ID=a", "DB_PASSWORD=a", "PGPASSWORD=a", "NPM_TOKEN=a", "ANTHROPIC_AUTH_TOKEN=a", "HARMLOS=ghp_abc", "DATABASE_URL=x", "HTTP_PROXY=http://ich:geheim@proxy:8080", "GOOGLE_APPLICATION_CREDENTIALS=/x", "AZURE_STORAGE_CONNECTION_STRING=x"}
	got := agentEnv(append(append([]string{}, bleibt...), weg...))
	if strings.Join(got, "|") != strings.Join(bleibt, "|") {
		t.Fatalf("falsch gefiltert:\n%v\nerwartet\n%v", got, bleibt)
	}
}

func TestRunCommandDoesNotSeeParentSecret(t *testing.T) {
	t.Setenv("KIZ_PROBE_TOKEN", "streng-vertraulich")
	cmd := "echo wert=$KIZ_PROBE_TOKEN"
	if runtime.GOOS == "windows" {
		cmd = "echo wert=%KIZ_PROBE_TOKEN%"
	}
	out, _, err := (&Workspace{schutz: func() (bool, bool) { return true, false }}).runCommand(t.TempDir(), cmd, 20)
	if err != nil || strings.Contains(out, "streng-vertraulich") || !strings.Contains(out, "wert=") {
		t.Fatalf("%q %v", out, err)
	}
}
