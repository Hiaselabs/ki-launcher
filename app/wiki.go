package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Offline-Wikipedia über Kiwix: Pakete (ZIM-Dateien) aus dem Kiwix-Katalog laden und mit
// kiwix-serve unter /wiki/ bereitstellen. Chat und Agent können darin suchen und lesen.

type WikiPkg struct {
	ID       string `json:"id"` // Name ohne Datum, z. B. wikipedia_de_all_nopic
	Name     string `json:"name"`
	Flavour  string `json:"flavour"`
	Lang     string `json:"lang"`
	Title    string `json:"title"`
	Summary  string `json:"summary"`
	Date     string `json:"date"`
	Articles int64  `json:"articles"`
	Size     int64  `json:"size"`
	URL      string `json:"url"`
	File     string `json:"file"`
}

type WikiMeta struct {
	ID   string `json:"id"`
	URL  string `json:"url"`
	Size int64  `json:"size"`
	Date string `json:"date"`
}

type WikiDL struct {
	ID     string  `json:"id"`
	File   string  `json:"file"`
	Total  int64   `json:"total"`
	Done   int64   `json:"done"`
	Mbps   float64 `json:"mbps"`
	State  string  `json:"state"` // downloading, paused, error, done
	Error  string  `json:"error,omitempty"`
	cancel context.CancelFunc
}

type Wiki struct {
	a       *App
	dir     string
	fixed   string // mitgelieferter kiwix-serve (Android)
	mu      sync.Mutex
	cat     []WikiPkg
	catAt   time.Time
	catSrc  string
	dl      *WikiDL
	srvCmd  *exec.Cmd
	srvPort int
	srvKey  string
	srvErr  string
	kbin    string
	kprep   bool
}

func NewWiki(a *App, dir string) *Wiki {
	os.MkdirAll(dir, 0o755)
	return &Wiki{a: a, dir: dir}
}

var wikiNameRe = regexp.MustCompile(`^wikipedia_(de|en)_(all|top)$`)
var zimDateRe = regexp.MustCompile(`^(.+)_(\d{4}-\d{2})\.zim$`)

// ---------- Katalog ----------

func (w *Wiki) Catalog(refresh bool) ([]WikiPkg, string) {
	w.mu.Lock()
	if w.cat != nil && !refresh && time.Since(w.catAt) < 12*time.Hour {
		c, s := w.cat, w.catSrc
		w.mu.Unlock()
		return c, s
	}
	w.mu.Unlock()
	var list []WikiPkg
	err := errors.New("offline")
	if !offline() {
		list, err = fetchKiwixCatalog()
	}
	src := "Kiwix-Katalog, live"
	if f := os.Getenv("KIZ_WIKI_CATALOG"); f != "" { // nur für Tests
		if b, e := os.ReadFile(f); e == nil && json.Unmarshal(b, &list) == nil {
			err, src = nil, "Testkatalog"
		}
	}
	if err != nil || len(list) == 0 {
		list = w.fallbackCatalog()
		src = "eingebaute Liste (Kiwix gerade nicht erreichbar)"
		if offline() {
			src = "eingebaute Liste (Offline-Modus)"
		}
	}
	w.mu.Lock()
	w.cat, w.catAt, w.catSrc = list, time.Now(), src
	w.mu.Unlock()
	return list, src
}

func fetchKiwixCatalog() ([]WikiPkg, error) {
	cl := webClient(12 * time.Second)
	req, _ := http.NewRequest("GET", "https://library.kiwix.org/catalog/v2/entries?category=wikipedia&lang=deu,eng&count=-1", nil)
	req.Header.Set("User-Agent", "KI-Zentrale/"+version)
	resp, err := cl.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("Kiwix antwortet mit %d", resp.StatusCode)
	}
	var feed struct {
		Entries []struct {
			Title    string `xml:"title"`
			Summary  string `xml:"summary"`
			Language string `xml:"language"`
			Name     string `xml:"name"`
			Flavour  string `xml:"flavour"`
			Articles int64  `xml:"articleCount"`
			Issued   string `xml:"issued"`
			Links    []struct {
				Rel    string `xml:"rel,attr"`
				Href   string `xml:"href,attr"`
				Length string `xml:"length,attr"`
			} `xml:"link"`
		} `xml:"entry"`
	}
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 20<<20)).Decode(&feed); err != nil {
		return nil, err
	}
	var out []WikiPkg
	for _, e := range feed.Entries {
		if !wikiNameRe.MatchString(e.Name) || e.Flavour == "" {
			continue
		}
		for _, l := range e.Links {
			if l.Rel != "http://opds-spec.org/acquisition/open-access" {
				continue
			}
			u := strings.TrimSuffix(l.Href, ".meta4")
			if !strings.HasPrefix(u, "https://") || !strings.HasSuffix(u, ".zim") {
				continue
			}
			size, _ := strconv.ParseInt(l.Length, 10, 64)
			file := u[strings.LastIndex(u, "/")+1:]
			date := ""
			if m := zimDateRe.FindStringSubmatch(file); m != nil {
				date = m[2]
			}
			lang := "de"
			if strings.Contains(e.Name, "_en_") {
				lang = "en"
			}
			out = append(out, WikiPkg{ID: e.Name + "_" + e.Flavour, Name: e.Name, Flavour: e.Flavour, Lang: lang, Title: e.Title, Summary: e.Summary,
				Date: date, Articles: e.Articles, Size: size, URL: u, File: file})
		}
	}
	// pro Paket nur die neueste Fassung
	best := map[string]WikiPkg{}
	for _, p := range out {
		if b, ok := best[p.ID]; !ok || p.Date > b.Date {
			best[p.ID] = p
		}
	}
	out = out[:0]
	for _, p := range best {
		out = append(out, p)
	}
	sortWiki(out)
	return out, nil
}

func sortWiki(l []WikiPkg) {
	fl := map[string]int{"maxi": 0, "nopic": 1, "mini": 2}
	sort.Slice(l, func(i, j int) bool {
		if l[i].Lang != l[j].Lang {
			return l[i].Lang == "de"
		}
		if l[i].Name != l[j].Name {
			return l[i].Name < l[j].Name
		}
		return fl[l[i].Flavour] < fl[l[j].Flavour]
	})
}

func (w *Wiki) fallbackCatalog() []WikiPkg {
	var cat struct {
		Wiki []WikiPkg `json:"wiki"`
	}
	json.Unmarshal(w.a.cat.Raw(), &cat)
	sortWiki(cat.Wiki)
	return cat.Wiki
}

func (w *Wiki) pkg(id string) (WikiPkg, bool) {
	list, _ := w.Catalog(false)
	for _, p := range list {
		if p.ID == id {
			return p, true
		}
	}
	return WikiPkg{}, false
}

// ---------- installierte Pakete ----------

type WikiInst struct {
	File  string `json:"file"`
	ID    string `json:"id"`
	Name  string `json:"name"`
	Date  string `json:"date"`
	Size  int64  `json:"size"`
	Alias string `json:"alias"` // Name in kiwix-serve ohne Datum
}

func (w *Wiki) Installed() []WikiInst {
	ents, _ := os.ReadDir(w.dir)
	out := []WikiInst{}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".zim") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		in := WikiInst{File: e.Name(), Size: info.Size(), Name: strings.TrimSuffix(e.Name(), ".zim")}
		in.Alias = in.Name
		if m := zimDateRe.FindStringSubmatch(e.Name()); m != nil {
			in.ID, in.Date, in.Alias = m[1], m[2], m[1]
		}
		out = append(out, in)
	}
	return out
}

// ---------- Download ----------

func (w *Wiki) Status() map[string]any {
	list, src := w.Catalog(false)
	w.mu.Lock()
	var dl *WikiDL
	if w.dl != nil {
		c := *w.dl
		dl = &c
	}
	srvOK := w.srvCmd != nil
	srvErr := w.srvErr
	w.mu.Unlock()
	if dl == nil {
		// angefangenen Download nach einem Neustart als pausiert zeigen
		for f, m := range w.a.state.WikiMetas() {
			if fi, err := os.Stat(filepath.Join(w.dir, f+".part")); err == nil {
				dl = &WikiDL{ID: m.ID, File: f, Total: m.Size, Done: fi.Size(), State: "paused"}
				break
			}
		}
	}
	return map[string]any{
		"catalog": list, "source": src, "installed": w.Installed(), "download": dl,
		"diskFreeGB": diskFree(w.dir), "diskTotalGB": diskTotal(w.dir),
		"server": map[string]any{"running": srvOK, "error": srvErr},
	}
}

func (w *Wiki) StartDownload(id string) error {
	p, ok := w.pkg(id)
	if !ok {
		return errors.New("Dieses Paket gibt es im Katalog nicht (mehr). Lade die Liste neu.")
	}
	w.mu.Lock()
	if w.dl != nil && w.dl.State == "downloading" {
		w.mu.Unlock()
		return errors.New("Es läuft schon ein Download.")
	}
	w.mu.Unlock()
	part := filepath.Join(w.dir, p.File+".part")
	var have int64
	if fi, err := os.Stat(part); err == nil {
		have = fi.Size()
	}
	need := float64(p.Size-have)/1e9 + 1
	if free := diskFree(w.dir); free > 0 && free < need {
		return fmt.Errorf("Zu wenig Speicher: Es fehlen %.1f GB. Frei sind %.1f GB, gebraucht werden %.1f GB plus 1 GB Reserve.", need-free, free, need-1)
	}
	w.a.state.Update(func(s *State) {
		if s.Wiki == nil {
			s.Wiki = map[string]WikiMeta{}
		}
		s.Wiki[p.File] = WikiMeta{ID: p.ID, URL: p.URL, Size: p.Size, Date: p.Date}
	})
	ctx, cancel := context.WithCancel(context.Background())
	d := &WikiDL{ID: p.ID, File: p.File, Total: p.Size, Done: have, State: "downloading", cancel: cancel}
	w.mu.Lock()
	w.dl = d
	w.mu.Unlock()
	logf("Wikipedia", "info", "Lädt %s, %s", p.File, gbText(float64(p.Size)/1e9))
	go w.download(ctx, d, p.URL)
	return nil
}

func (w *Wiki) setDL(d *WikiDL, f func()) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.dl == d {
		f()
	}
}

func (w *Wiki) download(ctx context.Context, d *WikiDL, u string) {
	part := filepath.Join(w.dir, d.File+".part")
	fail := func(msg string) {
		w.setDL(d, func() { d.State, d.Error, d.Mbps = "error", msg, 0 })
		logf("Wikipedia", "fehler", "%s", msg)
	}
	for attempt := 0; attempt < 6; attempt++ {
		if ctx.Err() != nil {
			w.setDL(d, func() { d.State, d.Mbps = "paused", 0 })
			return
		}
		var have int64
		if fi, err := os.Stat(part); err == nil {
			have = fi.Size()
		}
		actx, acancel := context.WithCancel(ctx)
		stall := time.AfterFunc(90*time.Second, acancel) // hängende Verbindung neu aufbauen
		req, _ := http.NewRequestWithContext(actx, "GET", u, nil)
		req.Header.Set("User-Agent", "KI-Zentrale/"+version)
		if have > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
		}
		resp, err := webClient(0).Do(req)
		if err != nil {
			stall.Stop()
			acancel()
			if ctx.Err() != nil {
				continue
			}
			time.Sleep(time.Duration(attempt+1) * 3 * time.Second)
			continue
		}
		stall.Reset(90 * time.Second)
		flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
		switch {
		case resp.StatusCode == 206:
		case resp.StatusCode == 200:
			flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
			have = 0
		case resp.StatusCode == 416 && have > 0:
			resp.Body.Close()
			stall.Stop()
			acancel()
			have = d.Total
		default:
			resp.Body.Close()
			stall.Stop()
			acancel()
			fail(fmt.Sprintf("Der Server antwortet mit %d.", resp.StatusCode))
			return
		}
		if have < d.Total || resp.StatusCode != 416 {
			f, err := os.OpenFile(part, flags, 0o644)
			if err != nil {
				resp.Body.Close()
				fail(err.Error())
				return
			}
			w.setDL(d, func() { d.Done = have })
			buf := make([]byte, 1<<20)
			last, lastB := time.Now(), have
			var werr error
			for {
				n, rerr := resp.Body.Read(buf)
				if n > 0 {
					stall.Reset(90 * time.Second)
					attempt = 0
					if _, werr = f.Write(buf[:n]); werr != nil {
						break
					}
					have += int64(n)
					if el := time.Since(last).Seconds(); el >= 1 {
						rate := float64(have-lastB) / 1e6 / el
						last, lastB = time.Now(), have
						w.setDL(d, func() {
							d.Done = have
							if d.Mbps == 0 {
								d.Mbps = rate
							} else {
								d.Mbps = d.Mbps*0.7 + rate*0.3
							}
						})
					}
				}
				if rerr != nil {
					break
				}
			}
			f.Close()
			resp.Body.Close()
			stall.Stop()
			acancel()
			w.setDL(d, func() { d.Done = have })
			if werr != nil {
				msg := werr.Error()
				if strings.Contains(strings.ToLower(msg), "no space") {
					msg = "Der Speicher ist voll. Gib Platz frei und setz den Download fort."
				}
				fail(msg)
				return
			}
		}
		if d.Total > 0 && have < d.Total {
			continue // Verbindung abgebrochen: dort weitermachen
		}
		dst := filepath.Join(w.dir, d.File)
		if err := os.Rename(part, dst); err != nil {
			fail(err.Error())
			return
		}
		// ältere Fassungen desselben Pakets entfernen
		for _, in := range w.Installed() {
			if in.ID == d.ID && in.File != d.File {
				os.Remove(filepath.Join(w.dir, in.File))
			}
		}
		w.a.state.Update(func(s *State) { delete(s.Wiki, d.File) })
		w.setDL(d, func() { d.State, d.Mbps, d.Done = "done", 0, d.Total })
		w.Restart()
		return
	}
	if ctx.Err() != nil {
		w.setDL(d, func() { d.State, d.Mbps = "paused", 0 })
		return
	}
	fail("Die Verbindung bricht immer wieder ab. Setz den Download später fort, er macht dort weiter.")
}

func (w *Wiki) Pause() {
	w.mu.Lock()
	d := w.dl
	w.mu.Unlock()
	if d != nil && d.cancel != nil {
		d.cancel()
	}
}

func (w *Wiki) Delete(file string) error {
	if file == "" || strings.ContainsAny(file, `/\`) || strings.Contains(file, "..") || !(strings.HasSuffix(file, ".zim") || strings.HasSuffix(file, ".part")) {
		return errors.New("Ungültige Datei.")
	}
	w.mu.Lock()
	if w.dl != nil && w.dl.State == "downloading" && (w.dl.File == file || w.dl.File+".part" == file) {
		w.mu.Unlock()
		return errors.New("Halte den Download zuerst an.")
	}
	if w.dl != nil && (w.dl.File == file || w.dl.File+".part" == file) {
		w.dl = nil
	}
	w.mu.Unlock()
	base := strings.TrimSuffix(file, ".part")
	os.Remove(filepath.Join(w.dir, base+".part"))
	w.a.state.Update(func(s *State) { delete(s.Wiki, base) })
	if strings.HasSuffix(file, ".zim") {
		w.stopServer()
		err := os.Remove(filepath.Join(w.dir, file))
		w.Restart()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// ---------- kiwix-serve ----------

func (w *Wiki) SetFixed(p string) { w.fixed = p }

// Feste Fassung der kiwix-tools samt SHA-256 je System. Kiwix bietet selbst keine Prüfsummen an, deshalb stehen sie hier.
// Bestimmt am 30.12.2026 mit einem GitHub-Actions-Lauf (Zweig kiwix-pruefsummen), je Datei zweimal geladen.
// Neue Fassung: Version und alle fünf Summen zusammen ändern.
const kiwixVersion = "3.8.1"

type kiwixPaket struct{ datei, sha256 string }

var kiwixPakete = map[string]kiwixPaket{
	"win-x86_64":         {"kiwix-tools_win-x86_64-3.8.1.zip", "fcd01ed2b93e9a68632c7863c83b9f66bf64406a66357be1df7b8b75596f3e45"},
	"macos-arm64":        {"kiwix-tools_macos-arm64-3.8.1.tar.gz", "222e8398ca50ac005a7e92cf0116e0c83e3c44c79cab0bb7f6537943d517e8d3"},
	"macos-x86_64":       {"kiwix-tools_macos-x86_64-3.8.1.tar.gz", "70219e56f7c274e1fc0db8487abdcc91bde9a6f2923958894c0c81ee24b06c01"},
	"linux-x86_64":       {"kiwix-tools_linux-x86_64-3.8.1.tar.gz", "46557f9a3c3eaada2556a957cf5bc662c07dc6286e8924e04fa3a173f83ff6dd"},
	"linux-aarch64-musl": {"kiwix-tools_linux-aarch64-musl-3.8.1.tar.gz", "09ba1f65d1e4dc3479f9eec198e6b6aa8992a698a7f4d97ef444ba49352c9220"},
}

var kiwixSysteme = map[string]string{"windows/amd64": "win-x86_64", "windows/arm64": "win-x86_64", "darwin/arm64": "macos-arm64",
	"darwin/amd64": "macos-x86_64", "linux/amd64": "linux-x86_64", "linux/arm64": "linux-aarch64-musl"}

var kiwixQuelle = "https://download.kiwix.org/release/kiwix-tools/"

// kiwixBin liefert kiwix-serve; auf dem PC wird es beim ersten Bedarf von download.kiwix.org geladen und geprüft.
func (w *Wiki) kiwixBin() (string, error) {
	if w.fixed != "" {
		return w.fixed, nil
	}
	return kiwixHolen(filepath.Join(w.a.dataDir, "kiwix"), kiwixSysteme[runtime.GOOS+"/"+runtime.GOARCH], offline())
}

func kiwixHolen(dir, plat string, ohneNetz bool) (string, error) {
	exe := filepath.Join(dir, exeName("kiwix-serve"))
	marke := filepath.Join(dir, "geprueft-"+kiwixVersion+".txt")
	_, err := os.Stat(exe)
	da := err == nil
	if _, err := os.Stat(marke); da && err == nil {
		return exe, nil
	}
	if !da {
		if p, err := exec.LookPath(exeName("kiwix-serve")); err == nil {
			return p, nil
		}
	}
	pk, ok := kiwixPakete[plat]
	if !ok {
		return "", errors.New("Für dieses System gibt es kein fertiges kiwix-serve.")
	}
	if da && ohneNetz { // Fassung einer älteren KI-Zentrale: läuft weiter, bis die geprüfte geladen werden kann
		return exe, nil
	}
	err = fetchKiwix(kiwixQuelle+pk.datei, dir, pk.sha256)
	if err == nil {
		if _, err = os.Stat(exe); err == nil {
			os.WriteFile(marke, []byte(pk.sha256+"  "+pk.datei+"\n"), 0o644)
			return exe, nil
		}
	}
	if da && !errors.Is(err, errKiwixSumme) {
		return exe, nil
	}
	return "", fmt.Errorf("kiwix-serve ließ sich nicht laden: %w", err)
}

var errKiwixSumme = errors.New("Prüfsumme von Kiwix passt nicht")

// fetchKiwix lädt ein Paket und packt es nur aus, wenn die hinterlegte Prüfsumme stimmt.
func fetchKiwix(u, dir, sum string) error {
	ext := ".tar.gz"
	if strings.HasSuffix(u, ".zip") {
		ext = ".zip"
	}
	cl := webClient(5 * time.Minute)
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", "KI-Zentrale/"+version)
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s: %d", u, resp.StatusCode)
	}
	os.MkdirAll(dir, 0o755)
	tmp := filepath.Join(dir, "download"+ext)
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, io.LimitReader(resp.Body, 400<<20))
	f.Close()
	defer os.Remove(tmp)
	if err != nil {
		return err
	}
	if err := pruefeSHA256(tmp, sum); err != nil { // Die Datei kommt oft von einem Spiegelserver
		return fmt.Errorf("%w: %v", errKiwixSumme, err)
	}
	want := map[string]bool{exeName("kiwix-serve"): true}
	write := func(name string, r io.Reader) error {
		out, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, r)
		out.Close()
		return err
	}
	if ext == ".zip" {
		zr, err := zip.OpenReader(tmp)
		if err != nil {
			return err
		}
		defer zr.Close()
		for _, zf := range zr.File {
			b := filepath.Base(zf.Name)
			if want[b] || strings.HasSuffix(strings.ToLower(b), ".dll") {
				rc, err := zf.Open()
				if err != nil {
					return err
				}
				err = write(b, rc)
				rc.Close()
				if err != nil {
					return err
				}
			}
		}
		return nil
	}
	gf, err := os.Open(tmp)
	if err != nil {
		return err
	}
	defer gf.Close()
	gz, err := gzip.NewReader(gf)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeReg && want[filepath.Base(h.Name)] {
			if err := write(filepath.Base(h.Name), tr); err != nil {
				return err
			}
		}
	}
}

func (w *Wiki) stopServer() {
	w.mu.Lock()
	c := w.srvCmd
	w.srvCmd, w.srvPort, w.srvKey = nil, 0, ""
	w.mu.Unlock()
	if c != nil && c.Process != nil {
		c.Process.Kill()
		c.Wait()
	}
}

// Restart startet kiwix-serve mit allen fertigen Paketen neu (oder beendet es, wenn keines da ist).
func (w *Wiki) Restart() {
	inst := w.Installed()
	key := ""
	var files []string
	for _, in := range inst {
		key += in.File + ";"
		files = append(files, filepath.Join(w.dir, in.File))
	}
	w.mu.Lock()
	same := key == w.srvKey && w.srvCmd != nil
	w.mu.Unlock()
	if same {
		return
	}
	w.stopServer()
	if len(files) == 0 {
		return
	}
	bin, err := w.kiwixBin()
	if err != nil {
		w.mu.Lock()
		w.srvErr = err.Error()
		w.mu.Unlock()
		return
	}
	port := freePort()
	args := append([]string{"--address=127.0.0.1", fmt.Sprintf("--port=%d", port), "--urlRootLocation=/wiki", "--nodatealiases", "--blockexternal", "--threads=4"}, files...)
	c := exec.Command(bin, args...)
	c.Dir = filepath.Dir(bin)
	c.Env = os.Environ()
	hideProc(c)
	logf, _ := os.Create(filepath.Join(w.dir, "kiwix-serve.log"))
	if logf != nil {
		c.Stdout, c.Stderr = logf, logf
	}
	if err := c.Start(); err != nil {
		w.mu.Lock()
		w.srvErr = "kiwix-serve startet nicht: " + err.Error()
		w.mu.Unlock()
		return
	}
	w.mu.Lock()
	w.srvCmd, w.srvPort, w.srvKey, w.srvErr = c, port, key, ""
	w.mu.Unlock()
	go func() {
		c.Wait()
		if logf != nil {
			logf.Close()
		}
		w.mu.Lock()
		if w.srvCmd == c {
			w.srvCmd, w.srvKey = nil, ""
			w.srvErr = "kiwix-serve hat sich beendet. Details in wiki/kiwix-serve.log."
		}
		w.mu.Unlock()
	}()
}

func (w *Wiki) port() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.srvCmd == nil {
		return 0
	}
	return w.srvPort
}

func (a *App) wikiProxy(rw http.ResponseWriter, r *http.Request) {
	p := a.wiki.port()
	if p == 0 {
		writeJSON(rw, 503, map[string]any{"error": "Die Offline-Wikipedia ist nicht gestartet. Lade unter „Wissen“ ein Paket."})
		return
	}
	target, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", p))
	rp := httputil.NewSingleHostReverseProxy(target)
	r.Header.Del("Origin")
	r.Header.Del("Cookie")
	rp.ServeHTTP(rw, r)
}

// ---------- Suche und Lesen (für Chat und Oberfläche) ----------

type WikiHit struct {
	Title   string `json:"title"`
	Path    string `json:"path"`
	Snippet string `json:"snippet"`
	Book    string `json:"book"`
}

var tagRe = regexp.MustCompile(`(?s)<[^>]*>`)

func stripTags(s string) string {
	return strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(s, "")))
}

func (w *Wiki) books(lang string) []WikiInst {
	var out []WikiInst
	for _, in := range w.Installed() {
		if lang == "" || strings.Contains(in.Name, "_"+lang+"_") {
			out = append(out, in)
		}
	}
	// ausführlichste Fassung zuerst: maxi, nopic, mini
	rank := func(n string) int {
		switch {
		case strings.Contains(n, "_maxi"):
			return 0
		case strings.Contains(n, "_nopic"):
			return 1
		}
		return 2
	}
	sort.Slice(out, func(i, j int) bool { return rank(out[i].Name) < rank(out[j].Name) })
	return out
}

func (w *Wiki) Search(q, lang string, n int) ([]WikiHit, error) {
	p := w.port()
	if p == 0 {
		return nil, errors.New("Die Offline-Wikipedia ist nicht gestartet.")
	}
	bs := w.books(lang)
	if len(bs) == 0 {
		bs = w.books("")
	}
	if len(bs) == 0 {
		return nil, errors.New("Keine Offline-Wikipedia installiert.")
	}
	if n <= 0 || n > 20 {
		n = 6
	}
	v := url.Values{"books.name": {bs[0].Alias}, "pattern": {q}, "format": {"xml"}, "pageLength": {strconv.Itoa(n)}}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Get(fmt.Sprintf("http://127.0.0.1:%d/wiki/search?%s", p, v.Encode()))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var rss struct {
		Items []struct {
			Title string `xml:"title"`
			Link  string `xml:"link"`
			Desc  string `xml:"description"`
		} `xml:"channel>item"`
	}
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&rss); err != nil {
		return nil, fmt.Errorf("Suche fehlgeschlagen (%d)", resp.StatusCode)
	}
	out := []WikiHit{}
	for _, it := range rss.Items {
		link := strings.TrimSpace(it.Link)
		if u, err := url.Parse(link); err == nil && u.Path != "" {
			link = u.EscapedPath()
		}
		if strings.HasPrefix(link, "/content/") {
			link = "/wiki" + link
		}
		if !strings.HasPrefix(link, "/wiki/content/") {
			continue
		}
		out = append(out, WikiHit{Title: stripTags(it.Title), Path: link, Snippet: stripTags(it.Desc), Book: bs[0].Alias})
	}
	return out, nil
}

var (
	dropRe  = regexp.MustCompile(`(?is)<(script|style|noscript|table|figure|sup|nav|footer)[^>]*>.*?</(script|style|noscript|table|figure|sup|nav|footer)>`)
	headRe  = regexp.MustCompile(`(?is)<h([1-4])[^>]*>(.*?)</h[1-4]>`)
	liRe    = regexp.MustCompile(`(?is)<li[^>]*>`)
	blockRe = regexp.MustCompile(`(?is)</(p|div|li|h[1-6]|dd|dt|tr|br)>|<br\s*/?>`)
	spaceRe = regexp.MustCompile(`[ \t\r\f\v]+`)
	nlRe    = regexp.MustCompile(`\n\s*\n\s*(\n\s*)+`)
)

func htmlToText(h string) string {
	if i := strings.Index(h, "<body"); i >= 0 {
		h = h[i:]
	}
	h = dropRe.ReplaceAllString(h, "")
	h = headRe.ReplaceAllStringFunc(h, func(m string) string {
		sm := headRe.FindStringSubmatch(m)
		return "\n\n" + strings.Repeat("#", int(sm[1][0]-'0')) + " " + stripTags(sm[2]) + "\n"
	})
	h = liRe.ReplaceAllString(h, "\n- ")
	h = blockRe.ReplaceAllString(h, "\n")
	t := html.UnescapeString(tagRe.ReplaceAllString(h, ""))
	t = spaceRe.ReplaceAllString(t, " ")
	lines := strings.Split(t, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	return strings.TrimSpace(nlRe.ReplaceAllString(strings.Join(lines, "\n"), "\n\n"))
}

func (w *Wiki) Read(path string, max int) (string, string, error) {
	p := w.port()
	if p == 0 {
		return "", "", errors.New("Die Offline-Wikipedia ist nicht gestartet.")
	}
	if !strings.HasPrefix(path, "/wiki/content/") || strings.Contains(path, "..") {
		return "", "", errors.New("Ungültiger Artikelpfad.")
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Get(fmt.Sprintf("http://127.0.0.1:%d%s", p, path))
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", "", fmt.Errorf("Artikel nicht gefunden (%d)", resp.StatusCode)
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	title := ""
	if m := regexp.MustCompile(`(?is)<title>(.*?)</title>`).FindSubmatch(b); m != nil {
		title = stripTags(string(m[1]))
	}
	t := htmlToText(string(b))
	if max <= 0 {
		max = 9000
	}
	if len(t) > max {
		cut := t[:max]
		if i := strings.LastIndex(cut, "\n"); i > max/2 {
			cut = cut[:i]
		}
		t = cut + "\n… (gekürzt)"
	}
	return title, t, nil
}

// ---------- HTTP ----------

func (a *App) apiWiki(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("refresh") == "1" {
		a.wiki.Catalog(true)
	}
	writeJSON(w, 200, a.wiki.Status())
}

func (a *App) apiWikiDownload(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := a.wiki.StartDownload(req.ID); err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) apiWikiPause(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		writeJSON(w, 405, map[string]any{"error": "POST erwartet"})
		return
	}
	a.wiki.Pause()
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) apiWikiDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		File string `json:"file"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := a.wiki.Delete(req.File); err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) apiWikiSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, 400, map[string]any{"error": "Suchbegriff fehlt."})
		return
	}
	n, _ := strconv.Atoi(r.URL.Query().Get("n"))
	hits, err := a.wiki.Search(q, r.URL.Query().Get("lang"), n)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"hits": hits})
}

func (a *App) apiWikiRead(w http.ResponseWriter, r *http.Request) {
	max, _ := strconv.Atoi(r.URL.Query().Get("max"))
	title, text, err := a.wiki.Read(r.URL.Query().Get("path"), max)
	if err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"title": title, "text": text})
}
