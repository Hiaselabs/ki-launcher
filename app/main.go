// KI-Zentrale: findet das beste lokale KI-Modell für die vorhandene Hardware,
// lädt es mit llama.cpp und startet Chat und Coding-Agent.
package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed web/index.html web/models.json
var webFS embed.FS

const version = "1.3"

type App struct {
	port    int
	dataDir string
	state   *Store
	cat     *CatalogSvc
	front   *FrontierSvc
	rt      *Runtime
	srv     *Server
	hw      *HWCache
	disc    *Discover
	chats   *Chats
	last    *LastStart // letzter Modellstart vor diesem Programmstart
	safe    bool       // sicherer Start: nichts lädt von selbst
	ws      *Workspace
	wiki    *Wiki
	fern    FernAgent // Coding-Agent für andere Geräte

	lanMu    sync.Mutex
	lanSrv   *http.Server
	lanURL   string
	lanStop  context.CancelFunc
	localTok string
}

func main() {
	port := flag.Int("port", 7777, "Port der Oberfläche")
	noBrowser := flag.Bool("no-browser", false, "Browser nicht automatisch öffnen")
	dataFlag := flag.String("data", "", "Datenordner")
	llamaFlag := flag.String("llama", "", "Fester Pfad zu llama-server (z. B. in der Android-App)")
	kiwixFlag := flag.String("kiwix", "", "Fester Pfad zu kiwix-serve (z. B. in der Android-App)")
	flag.Parse()

	dataDir := dataDirPath(*dataFlag)
	for _, d := range []string{dataDir, filepath.Join(dataDir, "models"), filepath.Join(dataDir, "runtime")} {
		os.MkdirAll(d, 0o755)
	}
	logbuch.open(dataDir)
	logf("Start", "info", "KI-Zentrale %s auf %s/%s", version, runtime.GOOS, runtime.GOARCH)
	initJob()
	platformInit(dataDir)

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		// Kurzes Zeitlimit: Ein eingefrorener alter Prozess hält den Port, antwortet aber nie.
		logf("Start", "warn", "Port %d ist belegt, suche einen freien", *port)
		u := fmt.Sprintf("http://127.0.0.1:%d/", *port)
		if r, e := (&http.Client{Timeout: 3 * time.Second}).Get(u + "api/ping"); e == nil && r.StatusCode == 200 {
			r.Body.Close()
			fmt.Println("KI-Zentrale läuft schon:", u)
			openBrowser(u)
			return
		}
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			logf("Start", "fehler", "Kein freier Port: %v", err)
			waitKey()
			return
		}
	}
	a := &App{dataDir: dataDir, localTok: os.Getenv("KIZ_LOCAL_TOKEN"), safe: os.Getenv("KIZ_SAFE") == "1"}
	appDataDir = dataDir
	appRef = a
	a.port = ln.Addr().(*net.TCPAddr).Port
	a.state = NewStore(filepath.Join(dataDir, "state.json"))
	a.cat = NewCatalog(dataDir)
	a.front = NewFrontier(dataDir)
	a.rt = NewRuntime(filepath.Join(dataDir, "runtime"))
	if *llamaFlag != "" {
		a.rt.SetFixed(*llamaFlag)
	}
	a.hw = NewHWCache(a)
	a.srv = NewServer(a)
	go a.srv.progressLog()
	a.checkLastStart()
	if a.last != nil && a.last.Crashed {
		logf("Start", "warn", "Beim letzten Mal brach der Start von %s mittendrin ab", a.last.Label)
	}
	if a.safe {
		logf("Start", "info", "Sicherer Start ohne Modell")
	}
	a.chats = NewChats(filepath.Join(dataDir, "chats"))
	a.disc = &Discover{}
	a.ws = NewWorkspace()
	a.ws.schutz = func() (bool, bool) { st := a.state.Get(); return st.Yolo, st.SchutzNetz }
	if platformName() != "android" {
		go schutzGeht()
	}
	a.wiki = NewWiki(a, filepath.Join(dataDir, "wiki"))
	if *kiwixFlag != "" {
		a.wiki.SetFixed(*kiwixFlag)
	}
	if !a.safe {
		go a.wiki.Restart()
	}

	u := fmt.Sprintf("http://127.0.0.1:%d/", a.port)
	fmt.Println("KI-Zentrale", version)
	fmt.Println("Oberfläche:  ", u)
	fmt.Println("Daten:       ", dataDir)
	fmt.Println("Dieses Fenster offen lassen. Schließen beendet die KI-Zentrale und das laufende Modell.")
	logf("Start", "ok", "Dienst läuft auf Port %d, bereit nach %s", a.port, sinceText(started))

	if !offline() {
		go a.rt.CheckLatest(0)
	}
	go func() { // neue Modelle: beim Start und danach alle sechs Stunden
		for {
			if !offline() {
				a.cat.Refresh(false)
				a.front.Refresh()
			}
			time.Sleep(6 * time.Hour)
		}
	}()
	go func() {
		t := time.Now()
		h := a.hw.Get(true)
		g := ""
		for _, x := range h.GPUs {
			g += ", " + x.Name
		}
		logf("Hardware", "info", "%s, %s RAM, %s frei%s, erkannt in %s", h.CPU.Name, gbText(h.RAM.TotalGB), gbText(h.RAM.FreeGB), g, sinceText(t))
	}()
	if a.state.Get().LAN {
		go a.setLAN(true)
	}
	if !*noBrowser {
		go func() { time.Sleep(400 * time.Millisecond); openBrowser(u) }()
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sig
		logf("Start", "info", "Beende das Programm")
		a.srv.Stop()
		a.wiki.stopServer()
		os.Exit(0)
	}()
	if err := http.Serve(ln, a.handler(false)); err != nil {
		fmt.Println(err)
	}
}

func dataDirPath(flagVal string) string {
	if flagVal != "" {
		return flagVal
	}
	switch runtime.GOOS {
	case "windows":
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "KI-Zentrale")
		}
	case "darwin":
		h, _ := os.UserHomeDir()
		return filepath.Join(h, "Library", "Application Support", "KI-Zentrale")
	}
	if d := os.Getenv("XDG_DATA_HOME"); d != "" {
		return filepath.Join(d, "ki-zentrale")
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".local", "share", "ki-zentrale")
}

func openBrowser(u string) {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	case "darwin":
		c = exec.Command("open", u)
	default:
		c = exec.Command("xdg-open", u)
	}
	c.Start()
}

func waitKey() {
	fmt.Println("Enter zum Beenden …")
	b := make([]byte, 1)
	os.Stdin.Read(b)
}

// ---------- HTTP ----------

func (a *App) handler(remote bool) http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("/", a.index)
	m.HandleFunc("/api/status", a.apiStatus)
	m.HandleFunc("/api/ping", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"app": "ki-zentrale", "version": version})
	})
	m.HandleFunc("/api/log", a.apiLog)
	m.HandleFunc("/api/chats", a.apiChats)
	m.HandleFunc("/api/chats/save", a.apiChatSave)
	m.HandleFunc("/api/chats/delete", a.apiChatDelete)
	m.HandleFunc("/api/hw", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, a.hw.Get(r.URL.Query().Get("refresh") == "1"))
	})
	m.HandleFunc("/api/catalog", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("refresh") == "1" {
			if !offline() {
				a.cat.Refresh(true)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(a.cat.JSON())
	})
	m.HandleFunc("/api/frontier", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("refresh") == "1" && !offline() {
			a.front.Refresh()
		}
		writeJSON(w, 200, a.front.JSON())
	})
	m.HandleFunc("/api/state", a.apiState)
	m.HandleFunc("/api/settings", a.apiSettings)
	m.HandleFunc("/api/model/start", a.apiStart)
	m.HandleFunc("/api/model/stop", func(w http.ResponseWriter, r *http.Request) {
		a.srv.Stop()
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	m.HandleFunc("/api/local", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"models": localModels(filepath.Join(a.dataDir, "models"))})
	})
	m.HandleFunc("/api/local/delete", a.apiDelete)
	m.HandleFunc("/api/agent", a.apiAgent)
	m.HandleFunc("/api/agent/install", a.apiAgentInstall)
	m.HandleFunc("/api/agent/launch", a.apiAgentLaunch)
	m.HandleFunc("/api/discover", func(w http.ResponseWriter, r *http.Request) {
		list, err := a.disc.Get(a.cat, r.URL.Query().Get("q"), discKind(r.URL.Query().Get("kind")))
		if err != nil {
			writeJSON(w, 200, map[string]any{"models": []any{}, "error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"models": list})
	})
	m.HandleFunc("/api/ws/open", a.apiWsOpen)
	m.HandleFunc("/api/ws/tool", a.apiWsTool)
	m.HandleFunc("/api/ws/undo", a.apiWsUndo)
	m.HandleFunc("/api/ws/decide", a.apiWsDecide)
	m.HandleFunc("/api/ws/schutz", a.apiWsSchutz)
	m.HandleFunc("/api/pickfolder", a.apiPickFolder)
	m.HandleFunc("/api/pair", a.apiPair)
	m.HandleFunc("/api/pair/reset", a.apiPairReset)
	m.HandleFunc("/api/peers", a.apiPeers)
	m.HandleFunc("/api/wiki", a.apiWiki)
	m.HandleFunc("/api/wiki/download", a.apiWikiDownload)
	m.HandleFunc("/api/wiki/pause", a.apiWikiPause)
	m.HandleFunc("/api/wiki/delete", a.apiWikiDelete)
	m.HandleFunc("/api/wiki/search", a.apiWikiSearch)
	m.HandleFunc("/api/wiki/read", a.apiWikiRead)
	m.HandleFunc("/wiki/", a.wikiProxy)
	m.HandleFunc("/v1/", a.proxy)
	return a.guard(remote, m)
}

// Im Heimnetz ohne Kopplung erreichbar: nur die Seite selbst und die Kopplung.
var lanOpen = map[string]bool{"GET /": true, "POST /api/pair": true}

// Auch gekoppelte Geräte dürfen am PC keine Fenster öffnen oder die Freigabe ändern.
var lanBlocked = map[string]bool{"POST /api/settings": true, "POST /api/pickfolder": true, "POST /api/agent/launch": true,
	"POST /api/agent/install": true, "POST /api/pair/reset": true, "POST /api/ws/decide": true, "POST /api/ws/schutz": true, "POST /api/log": true}

func (a *App) guard(remote bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if !remote && host != "127.0.0.1" && host != "localhost" {
			http.Error(w, "nur lokal erreichbar", 403)
			return
		}
		// Android: Andere Apps auf dem Handy erreichen 127.0.0.1 auch. Nur wer das Geheimnis der App kennt, kommt rein.
		if !remote && a.localTok != "" {
			c, err := r.Cookie("kiz_l")
			if err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(a.localTok)) != 1 {
				http.Error(w, "nur aus der KI-Zentrale-App", 403)
				return
			}
		}
		if remote {
			if !privateAddr(r.RemoteAddr) {
				http.Error(w, "nur aus dem Heimnetz erreichbar", 403)
				return
			}
			key := r.Method + " " + r.URL.Path
			if !lanOpen[key] && !a.tokenOK(r) {
				writeJSON(w, 401, map[string]any{"pair": true, "error": "Dieses Gerät ist noch nicht mit dem PC gekoppelt."})
				return
			}
			if lanBlocked[key] {
				writeJSON(w, 403, map[string]any{"error": "Das geht nur direkt am PC."})
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/ws/") && !a.fern.On() {
				writeJSON(w, 403, map[string]any{"error": "Der Coding-Agent ist für andere Geräte aus. Schalte ihn am PC ein: „Mehr“, „Handy und PC verbinden“."})
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), remoteKey{}, true))
		}
		if !remote && schutzSperrt(r) {
			writeJSON(w, 423, map[string]any{"error": "Der Agent führt gerade einen Befehl aus. Versuch es gleich noch einmal."})
			return
		}
		if o := r.Header.Get("Origin"); o != "" {
			ou, err := url.Parse(o)
			if err != nil || (ou.Host != r.Host) {
				http.Error(w, "fremde Herkunft", 403)
				return
			}
		}
		if r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/api/") && r.Header.Get("X-KIZ") != "1" {
			http.Error(w, "fehlender Header", 403)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *App) index(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	page, _ := webFS.ReadFile("web/index.html")
	cat := a.cat.Raw()
	cat = bytes.ReplaceAll(cat, []byte("</"), []byte("<\\/"))
	page = bytes.Replace(page, []byte("/*CATALOG*/"), cat, 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(page)
}

func (a *App) apiStatus(w http.ResponseWriter, r *http.Request) {
	st := a.state.Get()
	a.lanMu.Lock()
	lan := map[string]any{"on": a.lanSrv != nil, "url": a.lanURL}
	a.lanMu.Unlock()
	if !isRemote(r) && lan["on"] == true && schutzOffen.Load() == 0 {
		code, until := a.pairCode()
		lan["code"], lan["codeUntil"] = code, until.Format(time.RFC3339)
		devs := []map[string]any{}
		for _, d := range st.Devices {
			devs = append(devs, map[string]any{"id": d.ID, "name": d.Name, "created": d.Created, "lastSeen": d.LastSeen})
		}
		lan["devices"] = devs
		lan["asks"] = a.fern.Pending()
	}
	lan["agent"] = a.fern.On()
	if isRemote(r) && !a.fern.On() {
		st.Recent = nil // Ordnernamen gehen andere Geräte ohne Freigabe nichts an
	}
	writeJSON(w, 200, map[string]any{
		"app": "ki-zentrale", "version": version, "os": platformName(), "arch": runtime.GOARCH, "remote": isRemote(r),
		"hw":      a.hw.Get(false),
		"state":   map[string]any{"settings": st.Settings, "calib": st.Calib, "snap": st.Snap, "recent": st.Recent, "offline": st.Offline, "failed": st.Failed},
		"last":    a.last,
		"safe":    a.safe,
		"uptime":  int(time.Since(started).Seconds()),
		"cat":     a.cat.Version(),
		"runtime": a.rt.Status(),
		"server":  a.srv.Status(),
		"lan":     lan,
		"schutz":  a.schutz(),
	})
}

func (a *App) apiState(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		st := a.state.Get()
		if isRemote(r) { // Mit dem Kopplungscode könnte ein gekoppeltes Gerät heimlich weitere koppeln
			st.PairCode, st.PairCodeAt, st.Devices = "", "", nil
			if !a.fern.On() {
				st.Recent, st.LastDir = nil, ""
			}
		}
		writeJSON(w, 200, st)
		return
	}
	var req struct {
		Settings   map[string]any `json:"settings"`
		Snap       map[string]any `json:"snap"`
		CalibReset string         `json:"calibReset"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	a.state.Update(func(s *State) {
		if req.Settings != nil {
			s.Settings = req.Settings
		}
		if req.Snap != nil {
			s.Snap = req.Snap
		}
		if req.CalibReset != "" {
			keep := s.Calib[:0]
			for _, c := range s.Calib {
				if fmt.Sprint(c["hw"]) != req.CalibReset {
					keep = append(keep, c)
				}
			}
			s.Calib = keep
		}
	})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) apiSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LAN      *bool `json:"lan"`
		LANAgent *bool `json:"lanAgent"`
		Offline  *bool `json:"offline"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if req.Offline != nil {
		a.state.Update(func(s *State) { s.Offline = *req.Offline })
		logf("Einstellung", "info", "Offline-Modus %s", map[bool]string{true: "an", false: "aus"}[*req.Offline])
	}
	if req.LANAgent != nil {
		a.fern.Set(*req.LANAgent)
		logf("Heimnetz", "info", "Coding-Agent für andere Geräte %s", map[bool]string{true: "an", false: "aus"}[*req.LANAgent])
	}
	if req.LAN != nil {
		if !*req.LAN {
			a.fern.Set(false)
		}
		if err := a.setLAN(*req.LAN); err != nil {
			logf("Heimnetz", "fehler", "%v", err)
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		a.state.Update(func(s *State) { s.LAN = *req.LAN })
		logf("Heimnetz", "info", "Freigabe %s", map[bool]string{true: "an", false: "aus"}[*req.LAN])
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) setLAN(on bool) error {
	a.lanMu.Lock()
	defer a.lanMu.Unlock()
	if !on {
		if a.lanSrv != nil {
			a.lanSrv.Close()
			a.lanSrv = nil
			a.lanURL = ""
		}
		if a.lanStop != nil {
			a.lanStop()
			a.lanStop = nil
		}
		return nil
	}
	if a.lanSrv != nil {
		return nil
	}
	p := a.port + 1
	ln, err := net.Listen("tcp", fmt.Sprintf("0.0.0.0:%d", p))
	if err != nil {
		return fmt.Errorf("Port %d ist belegt", p)
	}
	srv := &http.Server{Handler: a.handler(true)}
	a.lanSrv = srv
	a.lanURL = fmt.Sprintf("http://%s:%d/", lanIP(), p)
	go srv.Serve(ln)
	ctx, cancel := context.WithCancel(context.Background())
	a.lanStop = cancel
	go a.startResponder(ctx)
	go a.pairCode()
	return nil
}

func lanIP() string {
	addrs, _ := net.InterfaceAddrs()
	other := ""
	for _, ad := range addrs {
		n, ok := ad.(*net.IPNet)
		if !ok || n.IP.To4() == nil || n.IP.IsLoopback() || n.IP.IsLinkLocalUnicast() {
			continue
		}
		if n.IP.IsPrivate() {
			return n.IP.String()
		}
		if other == "" {
			other = n.IP.String()
		}
	}
	if other != "" {
		return other
	}
	return "IP-DIESES-RECHNERS"
}

func (a *App) apiStart(w http.ResponseWriter, r *http.Request) {
	var req StartReq
	if !readJSON(w, r, &req) {
		return
	}
	if req.Repo == "" || strings.ContainsAny(req.Repo, " \"'`;&|<>") || strings.ContainsAny(req.Tag, " \"'`;&|<>") {
		writeJSON(w, 400, map[string]any{"error": "Ungültiges Modell."})
		return
	}
	if req.Ctx < 2048 || req.Ctx > 1048576 {
		req.Ctx = 32768
	}
	a.srv.Start(req)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) apiDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Key string `json:"key"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := deleteLocal(filepath.Join(a.dataDir, "models"), req.Key, a.srv.RunningRepo()); err != nil {
		logf("Speicher", "fehler", "Löschen ging nicht: %v", err)
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	logf("Speicher", "ok", "Modell gelöscht: %s", req.Key)
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) proxy(w http.ResponseWriter, r *http.Request) {
	port := a.srv.Port()
	if port == 0 {
		writeJSON(w, 503, map[string]any{"error": map[string]any{"message": "Kein Modell gestartet. Starte eines in der KI-Zentrale."}})
		return
	}
	target, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", port))
	p := httputil.NewSingleHostReverseProxy(target)
	p.FlushInterval = -1
	r.Header.Del("Origin")
	r.Header.Del("Cookie")
	r.Header.Set("Authorization", "Bearer "+a.srv.Key())
	chat := strings.HasSuffix(r.URL.Path, "/chat/completions")
	t, sw := time.Now(), &statusWriter{ResponseWriter: w, code: 200}
	p.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		if r.Context().Err() == nil {
			logf("Chat", "fehler", "Verbindung zum Modell abgerissen: %v", err)
		}
		w.WriteHeader(502)
	}
	if chat {
		logf("Chat", "detail", "Anfrage läuft")
	}
	defer func() { // auch wenn die Verbindung mitten in der Antwort endet
		switch {
		case sw.code >= 400 && sw.code != 502:
			logf("Chat", "fehler", "Das Modell antwortet mit %d nach %s", sw.code, sinceText(t))
		case chat && r.Context().Err() != nil:
			logf("Chat", "info", "Antwort abgebrochen nach %s", sinceText(t))
		case chat && sw.code < 400:
			logf("Chat", "ok", "Antwort fertig nach %s", sinceText(t))
		}
	}()
	p.ServeHTTP(sw, r)
}

// statusWriter merkt sich den Antwortcode fürs Logbuch. Unwrap lässt das Streamen der Antwort weiter zu.
type statusWriter struct {
	http.ResponseWriter
	code int
}

func (s *statusWriter) WriteHeader(c int) {
	s.code = c
	s.ResponseWriter.WriteHeader(c)
}
func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }
func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// ---------- Hilfen ----------

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// Chats dürfen Fotos enthalten, alles andere bleibt klein.
func readLimit(r *http.Request) int64 {
	if r.URL.Path == "/api/chats/save" {
		return 32 << 20
	}
	return 1 << 20
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.Method != "POST" {
		writeJSON(w, 405, map[string]any{"error": "POST erwartet"})
		return false
	}
	b, _ := io.ReadAll(io.LimitReader(r.Body, readLimit(r)))
	if err := json.Unmarshal(b, v); err != nil {
		writeJSON(w, 400, map[string]any{"error": "Ungültige Anfrage"})
		return false
	}
	return true
}

func freePort() int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 8091
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func atof(s string) float64 {
	f, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return f
}

func goos() string { return runtime.GOOS }

var appRef *App

var started = time.Now()

// offline: Der Nutzer hat automatische Verbindungen ins Internet abgeschaltet.
func offline() bool { return appRef != nil && appRef.state.Get().Offline }
