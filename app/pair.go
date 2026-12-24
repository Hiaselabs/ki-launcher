package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Kopplung fürs Heimnetz: Ein Gerät (Handy, anderer Rechner) gibt einmal den sechsstelligen Code ein,
// der am PC angezeigt wird, und bekommt dafür ein Cookie. Ohne Kopplung ist im Heimnetz nur die Startseite erreichbar.

type remoteKey struct{}

func isRemote(r *http.Request) bool { v, _ := r.Context().Value(remoteKey{}).(bool); return v }

func newCode() string {
	n, _ := rand.Int(rand.Reader, big.NewInt(1000000))
	return fmt.Sprintf("%06d", n.Int64())
}

func newToken() string {
	b := make([]byte, 24)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Gerät, das sich mit dem Code gekoppelt hat. Gespeichert wird nur der Hash des Tokens.
type PairedDevice struct {
	ID       string `json:"id"`
	Hash     string `json:"hash"`
	Name     string `json:"name"`
	Created  string `json:"created"`
	LastSeen string `json:"lastSeen"`
}

const codeTTL = 10 * time.Minute

func hashToken(t string) string {
	h := sha256.Sum256([]byte("kiz:" + t))
	return hex.EncodeToString(h[:])
}

// pairCode liefert den aktuellen Kopplungscode. Er gilt zehn Minuten und nur für ein Gerät.
func (a *App) pairCode() (string, time.Time) {
	st := a.state.Get()
	at, _ := time.Parse(time.RFC3339, st.PairCodeAt)
	if st.PairCode == "" || time.Since(at) > codeTTL {
		code, now := newCode(), time.Now()
		a.state.Update(func(s *State) { s.PairCode, s.PairCodeAt = code, now.Format(time.RFC3339) })
		return code, now.Add(codeTTL)
	}
	return st.PairCode, at.Add(codeTTL)
}

var lastSeenMu sync.Mutex
var lastSeenAt = map[string]time.Time{}

func (a *App) tokenOK(r *http.Request) bool { return a.deviceID(r) != "" }

// chatOwner trennt gespeicherte Chats nach Gerät: "lokal" oder die Kennung des gekoppelten Geräts.
func (a *App) chatOwner(r *http.Request) string {
	if !isRemote(r) {
		return "lokal"
	}
	if id := a.deviceID(r); chatIDRe.MatchString(id) {
		return "g-" + id
	}
	return "g-" + hashToken(a.deviceID(r))[:24]
}

// deviceID liefert die Kennung des gekoppelten Geräts, sonst "".
func (a *App) deviceID(r *http.Request) string {
	t := ""
	if c, err := r.Cookie("kiz_t"); err == nil {
		t = c.Value
	}
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		t = strings.TrimPrefix(h, "Bearer ")
	}
	if len(t) < 32 {
		return ""
	}
	hash := hashToken(t)
	for _, d := range a.state.Get().Devices {
		if subtle.ConstantTimeCompare([]byte(d.Hash), []byte(hash)) == 1 {
			// „zuletzt gesehen“ höchstens einmal pro Minute speichern
			lastSeenMu.Lock()
			due := time.Since(lastSeenAt[d.ID]) > time.Minute
			if due {
				lastSeenAt[d.ID] = time.Now()
			}
			lastSeenMu.Unlock()
			if due {
				id := d.ID
				a.state.Update(func(s *State) {
					for i := range s.Devices {
						if s.Devices[i].ID == id {
							s.Devices[i].LastSeen = time.Now().Format(time.RFC3339)
						}
					}
				})
			}
			return d.ID
		}
	}
	return ""
}

func deviceName(ua string) string {
	l := strings.ToLower(ua)
	switch {
	case strings.Contains(l, "android"):
		return "Android-Handy"
	case strings.Contains(l, "iphone"):
		return "iPhone"
	case strings.Contains(l, "ipad"):
		return "iPad"
	case strings.Contains(l, "windows"):
		return "Windows-PC"
	case strings.Contains(l, "mac os"):
		return "Mac"
	case strings.Contains(l, "linux"):
		return "Linux-Rechner"
	}
	return "Gerät"
}

// privateAddr: Zugriff über die Freigabe nur aus dem eigenen Netz (privat, Link-local, Tailscale/CGNAT).
func privateAddr(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
		return true
	}
	_, cgnat, _ := net.ParseCIDR("100.64.0.0/10")
	return cgnat.Contains(ip)
}

type pairLimiter struct {
	mu    sync.Mutex
	fails []time.Time
	until time.Time
}

var plim pairLimiter

func (a *App) apiPair(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code string `json:"code"`
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	plim.mu.Lock()
	if time.Now().Before(plim.until) {
		plim.mu.Unlock()
		writeJSON(w, 429, map[string]any{"error": "Zu viele falsche Versuche. Warte fünf Minuten."})
		return
	}
	plim.mu.Unlock()
	code := strings.TrimSpace(strings.ReplaceAll(req.Code, " ", ""))
	cur, _ := a.pairCode()
	if subtle.ConstantTimeCompare([]byte(code), []byte(cur)) != 1 {
		plim.mu.Lock()
		now := time.Now()
		keep := plim.fails[:0]
		for _, t := range plim.fails {
			if now.Sub(t) < 5*time.Minute {
				keep = append(keep, t)
			}
		}
		plim.fails = append(keep, now)
		if len(plim.fails) >= 5 {
			plim.until = now.Add(5 * time.Minute)
			plim.fails = nil
		}
		plim.mu.Unlock()
		logf("Heimnetz", "warn", "Kopplung mit falschem Code abgelehnt")
		writeJSON(w, 403, map[string]any{"error": "Falscher oder abgelaufener Code. Der aktuelle Code steht am PC unter „Mehr“, „Handy und PC verbinden“."})
		return
	}
	tok := newToken()
	name := deviceName(r.UserAgent())
	now := time.Now().Format(time.RFC3339)
	a.state.Update(func(s *State) {
		s.Devices = append(s.Devices, PairedDevice{ID: newToken()[:12], Hash: hashToken(tok), Name: name, Created: now, LastSeen: now})
		if len(s.Devices) > 12 {
			s.Devices = s.Devices[len(s.Devices)-12:]
		}
		s.PairCode, s.PairCodeAt = "", "" // Code ist verbraucht, der nächste wird neu erzeugt
	})
	logf("Heimnetz", "ok", "Gerät gekoppelt: %s", name)
	http.SetCookie(w, &http.Cookie{Name: "kiz_t", Value: tok, Path: "/", MaxAge: 400 * 24 * 3600, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	writeJSON(w, 200, map[string]any{"ok": true, "name": name})
}

// apiPairReset meldet alle Geräte ab (oder mit id nur eines) und erzeugt einen neuen Code.
func (a *App) apiPairReset(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	for _, d := range a.state.Get().Devices { // mit dem Gerät gehen auch seine Chats
		if (req.ID == "" || d.ID == req.ID) && chatIDRe.MatchString(d.ID) {
			a.chats.Delete("g-"+d.ID, "*")
		}
	}
	a.state.Update(func(s *State) {
		if req.ID == "" {
			s.Devices = nil
			s.PairCode, s.PairCodeAt = "", ""
			return
		}
		keep := s.Devices[:0]
		for _, d := range s.Devices {
			if d.ID != req.ID {
				keep = append(keep, d)
			}
		}
		s.Devices = keep
	})
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---------- PCs im Heimnetz finden (UDP) ----------

const discPort = 7779

type Peer struct {
	App     string `json:"app"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	Model   string `json:"model,omitempty"`
	Phase   string `json:"phase,omitempty"`
	OS      string `json:"os,omitempty"`
	Version string `json:"version,omitempty"`
}

func (a *App) startResponder(ctx context.Context) {
	pc, err := net.ListenPacket("udp4", fmt.Sprintf(":%d", discPort))
	if err != nil {
		return
	}
	go func() { <-ctx.Done(); pc.Close() }()
	buf := make([]byte, 64)
	for {
		n, addr, err := pc.ReadFrom(buf)
		if err != nil {
			return
		}
		if string(buf[:n]) != "KIZ?" {
			continue
		}
		a.lanMu.Lock()
		u := a.lanURL
		a.lanMu.Unlock()
		if u == "" {
			continue
		}
		host, _ := os.Hostname()
		st := a.srv.Status()
		p := Peer{App: "ki-zentrale", Name: host, URL: u, OS: platformName(), Version: version, Phase: fmt.Sprint(st["phase"])}
		if st["phase"] == "ready" {
			p.Model = fmt.Sprint(st["label"])
		}
		b, _ := json.Marshal(p)
		pc.WriteTo(b, addr)
	}
}

func broadcastAddrs() []string {
	out := []string{"255.255.255.255"}
	ifs, _ := net.Interfaces()
	for _, it := range ifs {
		if it.Flags&net.FlagUp == 0 || it.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := it.Addrs()
		for _, ad := range addrs {
			n, ok := ad.(*net.IPNet)
			if !ok || n.IP.To4() == nil {
				continue
			}
			ip := n.IP.To4()
			b := make(net.IP, 4)
			for i := range 4 {
				b[i] = ip[i] | ^n.Mask[i]
			}
			out = append(out, b.String())
		}
	}
	return out
}

func (a *App) apiPeers(w http.ResponseWriter, r *http.Request) {
	pc, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		writeJSON(w, 200, map[string]any{"peers": []Peer{}})
		return
	}
	defer pc.Close()
	for _, b := range broadcastAddrs() {
		if ua, err := net.ResolveUDPAddr("udp4", fmt.Sprintf("%s:%d", b, discPort)); err == nil {
			pc.WriteTo([]byte("KIZ?"), ua)
		}
	}
	a.lanMu.Lock()
	self := a.lanURL
	a.lanMu.Unlock()
	peers := []Peer{}
	seen := map[string]bool{}
	pc.SetReadDeadline(time.Now().Add(1200 * time.Millisecond))
	buf := make([]byte, 2048)
	for {
		n, from, err := pc.ReadFrom(buf)
		if err != nil {
			break
		}
		var p Peer
		if json.Unmarshal(buf[:n], &p) != nil || p.App != "ki-zentrale" || p.URL == self {
			continue
		}
		if p.URL = peerURL(p.URL, from); p.URL == "" || p.URL == self || seen[p.URL] {
			continue
		}
		seen[p.URL] = true
		peers = append(peers, p)
	}
	writeJSON(w, 200, map[string]any{"peers": peers})
}

func platformName() string {
	if certFile != "" || os.Getenv("KIZ_SOC") != "" {
		return "android"
	}
	return goos()
}
