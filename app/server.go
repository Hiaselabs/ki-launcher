package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

type StartReq struct {
	Repo     string  `json:"repo"`
	Tag      string  `json:"tag"`
	Alias    string  `json:"alias"`
	Label    string  `json:"label"`
	Ctx      int     `json:"ctx"`
	ExpectGB float64 `json:"expectGB"`
	ModelID  string  `json:"modelId"`
	EstGen   float64 `json:"estGen"`
	EstPp    float64 `json:"estPp"`
	HW       string  `json:"hw"`
	Vision   bool    `json:"vision"`  // Bildteil mitladen
	Tight    bool    `json:"tight"`   // knapp: Gewichte in der Datei lassen statt umzupacken
	NeedGB   float64 `json:"needGB"`  // geschätzter RAM-Bedarf
	NoFetch  bool    `json:"noFetch"` // nur starten, wenn alles schon geladen ist (mobile Daten)
}

func (r StartReq) key() string { return strings.ToLower(r.Repo) + ":" + strings.ToLower(r.Tag) }

type Bench struct {
	Gen  float64 `json:"gen"`
	Pp   float64 `json:"pp"`
	Est  float64 `json:"est,omitempty"`
	Date string  `json:"date"`
}

// Server startet llama-server als Kindprozess und beobachtet ihn.
type Server struct {
	a   *App
	key string

	mu         sync.Mutex
	gen        int
	req        StartReq
	phase      string
	port       int
	cmd        *exec.Cmd
	totalGB    float64
	doneGB     float64
	mbps       float64
	runtimePct float64
	bench      *Bench
	err        string
	log        []string
	sawLoad    bool
	vision     bool
	exit       string
	t0         time.Time
	args       []string
	phaseAt    time.Time // seit wann der aktuelle Schritt läuft
	lastByte   time.Time // wann zuletzt Daten ankamen
	cached     bool      // Modell lag schon komplett auf dem Gerät
	loadNoted  bool
	mode       string // Ladeart, siehe loadMode
	braked     bool   // Notbremse hat gestoppt
	ran        bool   // Modell war in diesem Start schon bereit
	help       map[string]string
	retries    int // Neustarts wegen hängendem Download
	memAt      time.Time
	memRSS     int64
	memAnon    int64
}

func NewServer(a *App) *Server { return &Server{a: a, phase: "idle", key: newToken()} }

// Key ist der Schlüssel, mit dem nur die KI-Zentrale den llama-server ansprechen darf.
func (s *Server) Key() string { return s.key }

func (s *Server) Status() map[string]any {
	rss, anon := s.mem()
	s.mu.Lock()
	defer s.mu.Unlock()
	m := map[string]any{
		"phase": s.phase, "label": s.req.Label, "repo": s.req.Repo, "tag": s.req.Tag, "alias": s.req.Alias,
		"ctx": s.req.Ctx, "modelId": s.req.ModelID,
		"totalGB": round2(s.totalGB), "doneGB": round2(s.doneGB), "mbps": round2(s.mbps), "runtimePct": round2(s.runtimePct),
		"error": s.err, "log": append([]string{}, s.log...), "vision": s.vision, "exit": s.exit, "args": append([]string{}, s.args...),
		"wantVision": s.req.Vision, "cached": s.cached, "retries": s.retries, "mode": s.mode,
		"memGB": round2(float64(rss) / (1 << 30)), "memAnonGB": round2(float64(anon) / (1 << 30)),
	}
	if s.phase == "loading" {
		m["loadPct"] = round2(loadPct(rss, anon, int64(s.doneGB*1e9)))
	}
	if !s.phaseAt.IsZero() {
		m["phaseSec"] = int(time.Since(s.phaseAt).Seconds())
	}
	if s.phase == "downloading" && !s.lastByte.IsZero() {
		m["idleSec"] = int(time.Since(s.lastByte).Seconds())
	}
	if !s.t0.IsZero() {
		m["sec"] = int(time.Since(s.t0).Seconds())
	}
	if s.bench != nil {
		m["bench"] = s.bench
	}
	return m
}

func round2(f float64) float64 { return float64(int(f*100+0.5)) / 100 }

// Port liefert den Port des laufenden llama-server, sonst 0.
func (s *Server) Port() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmd == nil || (s.phase != "ready" && s.phase != "loading") {
		return 0
	}
	return s.port
}

func (s *Server) RunningRepo() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmd == nil {
		return ""
	}
	return s.req.Repo
}

func (s *Server) Ready() (alias, label string, ctx int, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.req.Alias, s.req.Label, s.req.Ctx, s.phase == "ready"
}

func (s *Server) set(gen int, f func()) bool {
	s.mu.Lock()
	if gen != s.gen {
		s.mu.Unlock()
		return false
	}
	ph, at := s.phase, s.phaseAt
	f()
	now := s.phase
	if now != ph {
		s.phaseAt = time.Now()
	}
	s.mu.Unlock()
	if now != ph {
		s.logPhase(ph, now, at)
	}
	return true
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`)

func (s *Server) addLog(gen int, line string) {
	line = strings.TrimSpace(ansiRe.ReplaceAllString(line, ""))
	if line == "" {
		return
	}
	line = strings.ReplaceAll(line, s.key, "…")
	if !isProgressLine(line) {
		logf("llama.cpp", "detail", "%s", line)
	}
	begins := false
	s.set(gen, func() {
		// Fortschrittsbalken von llama.cpp überschreiben die letzte Zeile statt das Protokoll zu fluten
		if n := len(s.log); n > 0 && isProgressLine(line) && isProgressLine(s.log[n-1]) {
			s.log[n-1] = line
		} else {
			s.log = append(s.log, line)
			if len(s.log) > 200 {
				s.log = s.log[len(s.log)-200:]
			}
		}
		if loadRe.MatchString(line) {
			s.sawLoad = true
			if s.phase == "downloading" || s.phase == "starting" || s.phase == "loading" {
				s.phase, s.mbps, begins = "loading", 0, !s.loadNoted
				s.loadNoted = true
			}
		}
	})
	if begins { // sofort festhalten, denn ab hier kann das System die App wegen des RAM beenden
		s.remember("loading", "")
	}
}

var progRe = regexp.MustCompile(`\d+(\.\d+)?\s*%|\[=*>?\s*\]|\d+(\.\d+)?\s*[MG]i?B\s*/\s*\d`)
var loadRe = regexp.MustCompile(`(?i)llama_model_load|load_tensors|llama_model_loader: loaded meta|loading model|print_info: file format`)

func isProgressLine(l string) bool { return progRe.MatchString(l) && len(l) < 200 }

func (s *Server) Stop() {
	s.mu.Lock()
	s.gen++
	c := s.cmd
	s.cmd = nil
	if s.phase != "idle" && s.phase != "error" {
		s.phase = "stopped"
	}
	was, at := s.phase, s.phaseAt
	s.mu.Unlock()
	if c != nil && was == "stopped" {
		s.logPhase("", "stopped", at)
	}
	if c != nil && c.Process != nil {
		c.Process.Kill()
	}
	s.remember("stopped", "")
}

func (s *Server) Start(req StartReq) {
	s.Stop()
	s.mu.Lock()
	s.gen++
	gen := s.gen
	s.req = req
	s.phase = "starting"
	s.totalGB, s.doneGB, s.mbps, s.runtimePct = req.ExpectGB, 0, 0, 0
	s.bench, s.err, s.log, s.sawLoad, s.vision, s.exit, s.t0 = nil, "", nil, false, false, "", time.Now()
	s.phaseAt, s.lastByte, s.cached, s.retries, s.loadNoted, s.memAt, s.args = time.Now(), time.Now(), false, 0, false, time.Time{}, nil
	s.mu.Unlock()
	s.remember("starting", "")
	go s.run(gen, req, false, isLocal(filepath.Join(s.a.dataDir, "models"), req.Repo, req.Tag, req.Vision))
}

func (s *Server) fail(gen int, msg string) {
	if s.set(gen, func() {
		s.phase = "error"
		s.err = msg
		s.cmd = nil
	}) {
		s.remember("error", msg)
	}
}

// stallAfter: so lange dürfen beim Herunterladen keine Daten ankommen, bevor neu verbunden wird.
var stallAfter = 60 * time.Second

// run startet llama-server. plain: ohne Zusatzoptionen (ältere Fassungen). cached: Modell liegt schon komplett hier.
func (s *Server) run(gen int, req StartReq, plain, cached bool) {
	a := s.a
	// 1. llama.cpp bereitstellen
	if a.rt.Bin() == "" || !plain {
		s.set(gen, func() { s.phase = "runtime" })
		bin, err := a.rt.Ensure(a.cat.MinBuild(req.ModelID), func(p float64) {
			s.set(gen, func() { s.runtimePct = p })
		})
		if err != nil || bin == "" {
			msg := "llama.cpp konnte nicht geladen werden."
			if err != nil {
				msg += " " + strings.TrimSuffix(err.Error(), ".") + "."
				if strings.Contains(err.Error(), "erreichbar") || strings.Contains(err.Error(), "fehlgeschlagen:") || strings.Contains(err.Error(), "abgebrochen") {
					msg += " Prüfe die Internetverbindung."
				}
			}
			s.fail(gen, msg)
			return
		}
	}
	bin := a.rt.Bin()
	a.hw.Get(true) // Geräteliste mit der (neuen) Laufzeit auffrischen

	// 2. erwartete Größe, falls unbekannt (z. B. aus der Entdecken-Liste)
	if req.ExpectGB <= 0 && !cached {
		if gb := hfSize(req.Repo, req.Tag); gb > 0 {
			s.set(gen, func() { s.totalGB = gb })
		}
	}

	// 3. llama-server starten
	port := freePort()
	ref := req.Repo
	if req.Tag != "" {
		ref += ":" + req.Tag
	}
	var args []string
	if b := filepath.Base(bin); b == "llama" || b == "llama.exe" {
		args = append(args, "serve")
	}
	args = append(args, "-hf", ref, "-c", fmt.Sprint(req.Ctx), "--host", "127.0.0.1", "--port", fmt.Sprint(port), "--api-key", s.key)
	if !plain {
		alias := req.Alias
		if alias == "" {
			alias = "lokal"
		}
		args = append(args, "--alias", alias, "--jinja")
		if !req.Vision {
			args = append(args, "--no-mmproj")
		}
		hw := a.hw.Get(false)
		if _, free := memNow(); free > 0 {
			hw.RAM.FreeGB = free
		}
		mode := loadMode(phone, hw, req, a.state.Get().Failed[req.key()] != "")
		s.set(gen, func() { s.mode = mode })
		args = append(args, tuneArgs(mode, hw, mode == loadFast && s.helpHas(bin, "--load-mode"))...)
		if cached {
			args = append(args, "--offline") // nichts nachladen, auch nicht, wenn das Modell im Netz neuer ist
		}
	}
	s.set(gen, func() { s.args = hideKey(args) })
	modelsDir := filepath.Join(a.dataDir, "models")
	c := exec.Command(bin, args...)
	c.Dir = filepath.Dir(bin)
	c.Env = append(os.Environ(), "LLAMA_CACHE="+modelsDir)
	if runtime.GOOS == "linux" || runtime.GOOS == "android" {
		c.Env = append(c.Env, "LD_LIBRARY_PATH="+filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("LD_LIBRARY_PATH"))
	}
	if certFile != "" {
		c.Env = append(c.Env, "SSL_CERT_FILE="+certFile)
	}
	hideProc(c)
	pr, pw := io.Pipe()
	c.Stdout, c.Stderr = pw, pw
	if err := c.Start(); err != nil {
		s.fail(gen, "llama-server ließ sich nicht starten: "+err.Error())
		return
	}
	// Bis llama.cpp „loading model“ meldet, wird geladen, nicht in den RAM kopiert.
	first := "downloading"
	if cached {
		first = "loading"
	}
	s.mu.Lock()
	began := s.t0
	s.mu.Unlock()
	have, _ := modelBytes(modelsDir, req.Repo, req.Tag, req.Vision, began)
	if !s.set(gen, func() {
		s.cmd, s.port, s.phase, s.cached, s.lastByte, s.mbps = c, port, first, cached, time.Now(), 0
		s.braked, s.ran = false, false
		s.sawLoad, s.loadNoted, s.doneGB = false, false, float64(have)/1e9
	}) {
		c.Process.Kill()
		return
	}
	go func() {
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		sc.Split(scanCRLF)
		for sc.Scan() {
			s.addLog(gen, sc.Text())
		}
	}()
	exited, done := make(chan error, 1), make(chan struct{})
	go func() { err := c.Wait(); close(done); exited <- err; pw.Close() }()
	if phone {
		go s.brake(gen, c, done)
	}

	// 4. beobachten: Download-Fortschritt, Ladezustand, Bereitschaft
	cl := &http.Client{Timeout: 2 * time.Second}
	lastT, lastB, noted := time.Now(), have, ""
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case err := <-exited:
			s.exited(gen, req, err, plain, cached)
			return
		case <-tick.C:
		}
		s.mu.Lock()
		cur := s.gen == gen
		ph := s.phase
		s.mu.Unlock()
		if !cur {
			c.Process.Kill()
			return
		}
		if ph == "downloading" || ph == "loading" {
			if ph != noted {
				noted = ph
				s.remember(ph, "")
			}
			now, partial := modelBytes(modelsDir, req.Repo, req.Tag, req.Vision, began)
			el := time.Since(lastT).Seconds()
			stuck := false
			// llama-server antwortet schon vor dem Download mit „lädt“ (503). Das sagt also nichts über den RAM.
			// Es zählt die Zeile „loading model“ oder, falls sie einmal anders heißt: alles da und nichts kommt mehr.
			done := now > 0 && !partial && func() bool {
				s.mu.Lock()
				defer s.mu.Unlock()
				return time.Since(s.lastByte) > 5*time.Second
			}()
			s.set(gen, func() {
				if float64(now)/1e9 > s.doneGB {
					s.lastByte = time.Now()
				}
				s.doneGB = float64(now) / 1e9
				if s.phase == "downloading" && done {
					s.phase, s.mbps = "loading", 0
				}
				if s.totalGB < s.doneGB || s.phase == "loading" && !s.cached {
					s.totalGB = s.doneGB
				}
				if el >= 2 && s.phase == "downloading" {
					rate := float64(now-lastB) / 1e6 / el
					switch {
					case lastB == 0: // der erste Sprung kann der schon vorhandene Teil sein
					case s.mbps == 0:
						s.mbps = max(0, rate)
					default:
						s.mbps = max(0, s.mbps*0.7+rate*0.3)
					}
				}
				stuck = s.phase == "downloading" && !s.sawLoad && s.retries < 5 &&
					(s.totalGB == 0 || s.doneGB < s.totalGB*0.98) && time.Since(s.lastByte) > stallAfter
			})
			if el >= 2 {
				lastT, lastB = time.Now(), now
			}
			if stuck { // Verbindung steht, aber es kommt nichts mehr: neu verbinden, der Teil bleibt erhalten
				c.Process.Kill()
				<-exited
				s.set(gen, func() { s.retries++ })
				s.note(gen, "Seit einer Minute kamen keine Daten an, neue Verbindung")
				s.run(gen, req, plain, false)
				return
			}
			if resp, err := cl.Get(fmt.Sprintf("http://127.0.0.1:%d/health", port)); err == nil {
				resp.Body.Close()
				if resp.StatusCode == 200 {
					vis := s.hasVision(port)
					s.set(gen, func() { s.phase = "ready"; s.ran = true; s.mbps = 0; s.vision = vis })
					s.remember("ready", "")
					go s.benchmark(gen, req, port)
				}
			}
		}
	}
}

func (s *Server) exited(gen int, req StartReq, err error, plain, cached bool) {
	s.mu.Lock()
	cur := s.gen == gen
	ph := s.phase
	logs := strings.Join(s.log, "\n")
	load, mode, braked := s.sawLoad, s.mode, s.braked
	s.mu.Unlock()
	if !cur {
		return
	}
	how := "Code 0"
	if err != nil {
		how = err.Error()
	}
	s.set(gen, func() { s.exit = how })
	if ph != "ready" && cached && !plain && !load && !strings.Contains(how, "killed") {
		if req.NoFetch {
			s.fail(gen, "Vom Modell fehlt noch ein Teil. Geh ins WLAN und starte es noch einmal, dann lädt der Rest nach.")
			return
		}
		s.note(gen, "Neuer Versuch mit Internet, es fehlt noch etwas")
		s.run(gen, req, false, false)
		return
	}
	if ph != "ready" && !plain && regexp.MustCompile(`(?i)(unknown|invalid|unrecognized) (argument|option)|error: unknown`).MatchString(logs) {
		s.note(gen, "Neuer Versuch ohne Zusatzoptionen")
		s.run(gen, req, true, false)
		return
	}
	if ph == "loading" && mode == loadFast && strings.Contains(how, "killed") {
		s.note(gen, "Der RAM wurde knapp. Neuer Versuch, sparsam geladen")
		req.Tight = true
		s.run(gen, req, false, cached)
		return
	}
	msg := explain(logs)
	if strings.Contains(how, "killed") {
		msg = "Das System hat das Modell beendet, weil der Arbeitsspeicher nicht gereicht hat. Nimm ein kleineres Modell oder schließ andere Apps und versuch es noch einmal."
	}
	if braked && ph == "ready" {
		s.fail(gen, "Der RAM wurde knapp, deshalb hat die App das Modell gestoppt. Sonst hätte Android die App und vielleicht auch andere beendet. Schließ andere Apps und starte es neu.")
		return
	}
	if braked {
		msg = "Der RAM reicht für dieses Modell nicht. Die App hat rechtzeitig gestoppt. Nimm ein kleineres Modell oder schließ andere Apps und versuch es noch einmal."
	}
	if ph == "ready" {
		msg = "Das Modell hat sich beendet. " + msg
	}
	s.fail(gen, msg)
}

// explain übersetzt typische llama.cpp-Fehler in einen Satz mit Lösung.
func explain(logs string) string {
	l := strings.ToLower(logs)
	switch {
	case strings.Contains(l, "out of memory") || strings.Contains(l, "failed to allocate") || strings.Contains(l, "outofdevicememory") || strings.Contains(l, "unable to allocate"):
		return "Zu wenig Speicher. Nimm eine kleinere Variante, verringere die Kontextlänge in den Einstellungen oder schließ Programme."
	case strings.Contains(l, "no space left") || strings.Contains(l, "disk full"):
		return "Die Festplatte ist voll. Lösche alte Modelle in den Einstellungen."
	case regexp.MustCompile(`\b404\b|repository not found|no such repo|failed to fetch manifest|file not found on hf|invalid hf`).MatchString(l):
		return "Das Modell oder die Variante gibt es auf Hugging Face nicht (mehr). Lade den Katalog in den Einstellungen neu."
	case regexp.MustCompile(`\b40[13]\b|gated repo|access to model .* is restricted`).MatchString(l):
		return "Dieses Modell braucht eine Anmeldung bei Hugging Face. Nimm ein anderes Modell."
	case regexp.MustCompile(`could not resolve|couldn't resolve|curl_easy_perform\(\) failed|connection timed out|network is unreachable|failed to connect`).MatchString(l):
		return "Keine Verbindung zu Hugging Face. Prüfe die Internetverbindung und starte erneut; der Download setzt dort fort, wo er war."
	case strings.Contains(l, "unknown model architecture") || strings.Contains(l, "unknown architecture"):
		return "Diese llama.cpp-Fassung kennt das Modell noch nicht. Starte erneut, dann wird llama.cpp aktualisiert."
	case strings.Contains(l, "address already in use") || strings.Contains(l, "couldn't bind") || strings.Contains(l, "failed to bind"):
		return "Der interne Port war belegt. Starte einfach noch einmal."
	}
	lines := strings.Split(strings.TrimSpace(logs), "\n")
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-30; i-- {
		ll := strings.ToLower(lines[i])
		if strings.Contains(ll, "error") || strings.Contains(ll, "failed") {
			return "llama.cpp meldet: " + lines[i]
		}
	}
	return "llama.cpp hat sich unerwartet beendet. Details im Protokoll."
}

// benchmark misst nach dem Start einmal Lese- und Schreibtempo und speichert es als Kalibrierung.
func (s *Server) benchmark(gen int, req StartReq, port int) {
	time.Sleep(500 * time.Millisecond)
	s.mu.Lock()
	mode := s.mode
	s.mu.Unlock()
	if req.HW != "" && s.a.measuredRecently(req, mode) {
		return
	}
	rep, n := 18, 128
	if runtime.GOOS == "android" { // kürzer messen, damit der Chat nicht warten muss
		rep, n = 4, 48
	}
	para := "Die KI-Zentrale misst hier kurz, wie schnell das Modell auf diesem Rechner liest und schreibt. Dafür liest es diesen Absatz mehrmals und schreibt danach einen kurzen Text. "
	prompt := strings.Repeat(para, rep) + "\nFasse den Text oben in eigenen Worten zusammen:\n"
	body, _ := json.Marshal(map[string]any{"prompt": prompt, "n_predict": n, "temperature": 0, "cache_prompt": false, "ignore_eos": true})
	cl := &http.Client{Timeout: 10 * time.Minute}
	breq, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/completion", port), bytes.NewReader(body))
	breq.Header.Set("Content-Type", "application/json")
	breq.Header.Set("Authorization", "Bearer "+s.key)
	resp, err := cl.Do(breq)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	var out struct {
		Timings struct {
			PredictedPerSecond float64 `json:"predicted_per_second"`
			PromptPerSecond    float64 `json:"prompt_per_second"`
		} `json:"timings"`
	}
	if json.NewDecoder(resp.Body).Decode(&out) != nil || out.Timings.PredictedPerSecond <= 0 {
		return
	}
	b := &Bench{Gen: round2(out.Timings.PredictedPerSecond), Pp: round2(out.Timings.PromptPerSecond), Est: round2(req.EstGen), Date: time.Now().Format(time.RFC3339)}
	if !s.set(gen, func() { s.bench = b }) {
		return
	}
	logf("Modell", "ok", "Tempo gemessen: %s Tokens/s schreiben, %s lesen", num1(b.Gen), num1(b.Pp))
	if req.HW != "" && req.ModelID != "" && req.EstGen > 0 {
		s.a.state.Update(func(st *State) {
			st.Calib = append(st.Calib, map[string]any{
				"hw": req.HW, "model": req.ModelID, "name": req.Label, "tag": req.Tag,
				"gen": b.Gen, "pp": b.Pp, "est": round2(req.EstGen), "estPp": round2(req.EstPp), "date": b.Date, "mode": mode,
			})
		})
	}
}

func scanCRLF(data []byte, atEOF bool) (int, []byte, error) {
	if atEOF && len(data) == 0 {
		return 0, nil, nil
	}
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF {
		return len(data), data, nil
	}
	return 0, nil, nil
}

// hfSize schätzt die Downloadgröße eines Repos (für Modelle außerhalb des Katalogs).
func hfSize(repo, tag string) float64 {
	if offline() {
		return 0
	}
	cl := &http.Client{Timeout: 8 * time.Second}
	req, _ := http.NewRequest("GET", "https://huggingface.co/api/models/"+repo+"?blobs=true", nil)
	req.Header.Set("User-Agent", "KI-Zentrale/"+version)
	resp, err := cl.Do(req)
	if err != nil {
		return 0
	}
	defer resp.Body.Close()
	var m struct {
		Siblings []struct {
			Name string `json:"rfilename"`
			Size int64  `json:"size"`
		} `json:"siblings"`
	}
	if json.NewDecoder(resp.Body).Decode(&m) != nil {
		return 0
	}
	want := strings.ToLower(tag)
	if want == "" {
		want = "q4_k_m"
	}
	var sum int64
	for _, f := range m.Siblings {
		n := strings.ToLower(f.Name)
		if strings.HasSuffix(n, ".gguf") && !strings.Contains(n, "mmproj") && strings.Contains(n, want) {
			sum += f.Size
		}
	}
	return float64(sum) / 1e9
}
