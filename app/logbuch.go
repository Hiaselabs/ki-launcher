package main

import (
	"bufio"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Das Logbuch sammelt, was das Programm tut: Start, Listen, Downloads, Modellstarts, Fehler.
// Es steht live in der Oberfläche, in der Konsole und in protokoll.log, damit nach einem Absturz
// auch der Lauf davor lesbar ist. Chatinhalte, Suchbegriffe und Schlüssel kommen nie hinein.

type LogLine struct {
	N     int    `json:"n"`
	T     int64  `json:"t"` // Unix-Zeit in Millisekunden
	Area  string `json:"a"`
	Level string `json:"l"` // info, ok, warn, fehler, detail
	Msg   string `json:"m"`
	Old   bool   `json:"o,omitempty"` // aus einem früheren Programmlauf
}

const logKeep, logFileMax = 1500, 1 << 20

type Logbuch struct {
	mu    sync.Mutex
	lines []LogLine
	next  int
	path  string
	f     *os.File
	size  int64
	wake  chan struct{} // wird bei jeder neuen Zeile geschlossen und ersetzt
}

var logbuch = &Logbuch{next: 1, wake: make(chan struct{})}

// open liest das Ende des letzten Protokolls ein und schreibt ab jetzt dort weiter.
func (l *Logbuch) open(dir string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.path = filepath.Join(dir, "protokoll.log")
	var old []LogLine
	if f, err := os.Open(l.path); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			if x, ok := parseLog(sc.Text()); ok {
				old = append(old, x)
			}
		}
		f.Close()
	}
	if n := len(old); n > 400 {
		old = old[n-400:]
	}
	now := l.lines
	l.lines, l.next = nil, 1
	for _, x := range append(old, now...) {
		x.N = l.next
		l.next++
		l.lines = append(l.lines, x)
	}
	l.f, _ = os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if l.f != nil {
		if fi, err := l.f.Stat(); err == nil {
			l.size = fi.Size()
		}
		for _, x := range now {
			l.write(x)
		}
	}
}

func parseLog(s string) (LogLine, bool) {
	p := strings.SplitN(s, "\t", 4)
	if len(p) != 4 {
		return LogLine{}, false
	}
	t, err := strconv.ParseInt(p[0], 10, 64)
	if err != nil {
		return LogLine{}, false
	}
	return LogLine{T: t, Area: p[1], Level: p[2], Msg: p[3], Old: true}, true
}

func (l *Logbuch) write(x LogLine) {
	if l.f == nil {
		return
	}
	if l.size > logFileMax { // eine alte Datei bleibt, damit das Protokoll nie endlos wächst
		l.f.Close()
		os.Remove(l.path + ".alt")
		os.Rename(l.path, l.path+".alt")
		l.f, _ = os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		l.size = 0
		if l.f == nil {
			return
		}
	}
	n, _ := fmt.Fprintf(l.f, "%d\t%s\t%s\t%s\n", x.T, x.Area, x.Level, x.Msg)
	l.size += int64(n)
}

func (l *Logbuch) add(area, level, msg string) {
	msg = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < 32 {
			return ' '
		}
		return r
	}, msg))
	if h, _ := os.UserHomeDir(); len(h) > 3 { // Benutzernamen aus Pfaden heraushalten
		msg = strings.ReplaceAll(msg, h, "~")
	}
	if r := []rune(msg); len(r) > 600 {
		msg = string(r[:600]) + " …"
	}
	if msg == "" {
		return
	}
	l.mu.Lock()
	x := LogLine{N: l.next, T: time.Now().UnixMilli(), Area: area, Level: level, Msg: msg}
	l.next++
	l.lines = append(l.lines, x)
	if len(l.lines) > logKeep {
		l.lines = append([]LogLine{}, l.lines[len(l.lines)-logKeep+200:]...)
	}
	l.write(x)
	close(l.wake)
	l.wake = make(chan struct{})
	l.mu.Unlock()
	if level != "detail" {
		mark := ""
		if level == "fehler" {
			mark = "FEHLER "
		}
		fmt.Printf("%s %s%s: %s\n", time.Now().Format("15:04:05"), mark, area, msg)
	}
}

func logf(area, level, format string, v ...any) { logbuch.add(area, level, fmt.Sprintf(format, v...)) }

// after liefert alle Zeilen nach n und einen Kanal, der sich bei der nächsten Zeile schließt.
func (l *Logbuch) after(n int) ([]LogLine, int, <-chan struct{}) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if n >= l.next { // Programm wurde neu gestartet, die Seite kennt noch alte Nummern
		n = 0
	}
	i := len(l.lines)
	for i > 0 && l.lines[i-1].N > n {
		i--
	}
	return append([]LogLine{}, l.lines[i:]...), l.next - 1, l.wake
}

func (l *Logbuch) clear() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = nil
	os.Remove(l.path + ".alt")
	if l.f != nil {
		l.f.Truncate(0)
		l.size = 0
	}
}

// apiLog liefert neue Zeilen. Mit wait=1 wartet die Antwort bis zu 20 Sekunden auf die nächste, so läuft das Protokoll live mit.
func (a *App) apiLog(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" { // Fehler aus der Oberfläche
		var q struct {
			Msg   string `json:"msg"`
			Clear bool   `json:"clear"`
		}
		if !readJSON(w, r, &q) {
			return
		}
		if q.Clear {
			logbuch.clear()
			logf("Protokoll", "info", "geleert")
		} else if q.Msg != "" {
			logf("Oberfläche", "fehler", "%s", q.Msg)
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	n, _ := strconv.Atoi(r.URL.Query().Get("after"))
	lines, last, wake := logbuch.after(n)
	if len(lines) == 0 && r.URL.Query().Get("wait") == "1" {
		t := time.NewTimer(20 * time.Second)
		defer t.Stop()
		select {
		case <-wake:
			time.Sleep(60 * time.Millisecond) // kurz sammeln, oft kommen mehrere Zeilen auf einmal
			lines, last, _ = logbuch.after(n)
		case <-t.C:
		case <-r.Context().Done():
			return
		}
	}
	writeJSON(w, 200, map[string]any{"lines": lines, "last": last})
}

// ---------- Modellstart ----------

func sinceText(t time.Time) string {
	d := time.Since(t).Round(time.Second)
	if d < time.Minute {
		return strings.Replace(fmt.Sprintf("%.1f s", time.Since(t).Seconds()), ".", ",", 1)
	}
	return fmt.Sprintf("%d min %d s", int(d.Minutes()), int(d.Seconds())%60)
}

func num1(f float64) string { return strings.Replace(fmt.Sprintf("%.1f", f), ".", ",", 1) }

func gbText(f float64) string { return num1(f) + " GB" }

// logPhase hält jeden Schritt eines Modellstarts fest. Aufruf ohne gehaltene Sperre.
func (s *Server) logPhase(from, to string, since time.Time) {
	s.mu.Lock()
	name := s.req.Label
	if name == "" {
		name = s.req.Repo
	}
	if s.req.Tag != "" {
		name += " " + s.req.Tag
	}
	total, done, cached, mode, err, t0, exit := s.totalGB, s.doneGB, s.cached, s.mode, s.err, s.t0, s.exit
	s.mu.Unlock()
	if from == "downloading" && to == "loading" {
		logf("Modell", "ok", "Download fertig, %s in %s", gbText(done), sinceText(since))
	}
	switch to {
	case "runtime":
		logf("Modell", "info", "Prüfe das Programm llama.cpp")
	case "downloading":
		if done > 0.01 {
			logf("Modell", "info", "Lädt %s herunter, %s von %s sind schon da", name, gbText(done), gbText(total))
		} else {
			logf("Modell", "info", "Lädt %s herunter, %s", name, gbText(total))
		}
	case "loading":
		how := ""
		if cached {
			how = ", liegt schon auf dem Gerät"
		}
		if mode != "" {
			how += ", Ladeart " + mode
		}
		_, free := memNow()
		logf("Modell", "info", "Lädt %s in den RAM%s, %s sind frei", name, how, gbText(free))
	case "ready":
		logf("Modell", "ok", "%s ist bereit, gesamt %s", name, sinceText(t0))
	case "stopped":
		logf("Modell", "info", "%s gestoppt", name)
	case "error":
		if exit != "" {
			err += " (" + exit + ")"
		}
		logf("Modell", "fehler", "%s: %s", name, err)
	}
}

// note schreibt einen eigenen Hinweis ins Modellprotokoll und ins Logbuch.
func (s *Server) note(gen int, text string) {
	if s.set(gen, func() { s.log = append(s.log, "— "+text+" —") }) {
		logf("Modell", "warn", "%s", text)
	}
}

// overall ist der Fortschritt für Balken außerhalb der Oberfläche (Benachrichtigung). pct -1: unbekannt.
func overall(st map[string]any) (pct int, text string) {
	f := func(k string) float64 { v, _ := st[k].(float64); return v }
	name, _ := st["label"].(string)
	switch st["phase"] {
	case "starting":
		return -1, name + " wird vorbereitet"
	case "runtime":
		return int(f("runtimePct")), "llama.cpp wird geladen"
	case "downloading":
		if t := f("totalGB"); t > 0 {
			p := min(100, int(f("doneGB")/t*100))
			return p, fmt.Sprintf("%s: %d %% von %s geladen", name, p, gbText(t))
		}
		return -1, name + " wird geladen"
	case "loading":
		p := -1
		if v := f("loadPct"); v > 0 {
			p = int(v)
		}
		return p, name + " kommt in den RAM"
	case "ready":
		return 100, name + " ist bereit"
	case "error":
		return -2, name + ": Start hat nicht geklappt"
	}
	return -2, ""
}

// progressLog schreibt beim Herunterladen alle zehn Prozent eine Zeile. In der Android-App meldet es den
// Stand außerdem über die Standardausgabe (Zeilen mit @@), damit die Benachrichtigung einen Balken zeigt.
func (s *Server) progressLog() {
	last, step := "", 0
	for range time.Tick(time.Second) {
		s.mu.Lock()
		ph := s.phase
		s.mu.Unlock()
		if ph == "idle" && last == "" {
			continue
		}
		busy := ph == "starting" || ph == "runtime" || ph == "downloading" || ph == "loading"
		if !busy && strings.HasSuffix(last, "|"+ph) {
			continue
		}
		st := s.Status()
		pct, text := overall(st)
		if ph != "downloading" {
			step = 0
		} else if pct/10 > step && pct < 100 {
			step = pct / 10
			mb, _ := st["mbps"].(float64)
			speed := ""
			if mb >= 0.05 {
				speed = ", " + num1(mb) + " MB/s"
			}
			logf("Modell", "info", "Download %d %%%s", step*10, speed)
		}
		cur := fmt.Sprintf("%d|%s|%s", pct, text, ph)
		if cur != last {
			last = cur
			if s.a.localTok != "" {
				fmt.Printf("@@%d|%s\n", pct, text)
			}
		}
	}
}
