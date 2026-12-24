package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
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
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Runtime verwaltet llama.cpp. Es wird die Vulkan-Fassung geladen (bzw. Metal auf dem Mac),
// die mit Grafikkarten von NVIDIA, AMD und Intel läuft und sonst auf den Prozessor ausweicht.
type Runtime struct {
	dir   string
	fixed string // fest mitgelieferte llama-server-Datei (Android-App)

	mu         sync.Mutex
	bin        string
	ver        string
	verAt      time.Time
	latestTag  string
	latestURL  string
	latestName string
	latestSum  string // Prüfsumme von GitHub („sha256:…“)
	installing bool
	pct        float64
	err        string
}

func NewRuntime(dir string) *Runtime {
	r := &Runtime{dir: dir}
	r.scan()
	return r
}

func buildNum(tag string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(tag), "b"))
	return n
}

// scan sucht die neueste installierte Fassung im Laufzeit-Ordner.
func (r *Runtime) scan() {
	ents, _ := os.ReadDir(r.dir)
	var tags []string
	for _, e := range ents {
		if e.IsDir() && strings.HasPrefix(e.Name(), "b") {
			if _, err := os.Stat(filepath.Join(r.dir, e.Name(), "version.txt")); err == nil {
				tags = append(tags, e.Name())
			}
		}
	}
	sort.Slice(tags, func(i, j int) bool { return buildNum(tags[i]) > buildNum(tags[j]) })
	for _, t := range tags {
		if b := findServerBin(filepath.Join(r.dir, t)); b != "" {
			fi, _ := os.Stat(filepath.Join(r.dir, t, "version.txt"))
			r.mu.Lock()
			r.bin, r.ver = b, t
			if fi != nil {
				r.verAt = fi.ModTime()
			}
			r.mu.Unlock()
			// ältere Fassungen aufräumen
			for _, old := range tags {
				if old != t {
					os.RemoveAll(filepath.Join(r.dir, old))
				}
			}
			return
		}
	}
}

func exeName(n string) string {
	if runtime.GOOS == "windows" {
		return n + ".exe"
	}
	return n
}

func findServerBin(root string) string {
	var server, unified string
	filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return nil
		}
		switch fi.Name() {
		case exeName("llama-server"):
			if server == "" {
				server = p
			}
		case exeName("llama"):
			if unified == "" {
				unified = p
			}
		}
		return nil
	})
	if server != "" {
		return server
	}
	return unified
}

func (r *Runtime) SetFixed(p string) { r.fixed = p }

// Bin liefert den Pfad zu llama-server (oder dem neuen „llama“), sonst eine Installation im PATH.
func (r *Runtime) Bin() string {
	if r.fixed != "" {
		return r.fixed
	}
	r.mu.Lock()
	b := r.bin
	r.mu.Unlock()
	if b != "" {
		return b
	}
	if p, err := exec.LookPath(exeName("llama-server")); err == nil {
		return p
	}
	return ""
}

func (r *Runtime) Status() map[string]any {
	if r.fixed != "" {
		return map[string]any{"installed": true, "version": "in der App enthalten"}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	inst := r.bin != ""
	ver := r.ver
	if !inst {
		if p, err := exec.LookPath(exeName("llama-server")); err == nil {
			inst, ver = true, "aus dem System ("+p+")"
		}
	}
	return map[string]any{"installed": inst, "version": ver, "latest": r.latestTag, "installing": r.installing, "pct": r.pct, "error": r.err}
}

// llamaAPI: Adresse der llama.cpp-Releases, im Test ersetzt.
var llamaAPI = "https://api.github.com/repos/ggml-org/llama.cpp"

type ghRelease struct {
	Tag    string `json:"tag_name"`
	Draft  bool   `json:"draft"`
	Assets []struct {
		Name   string `json:"name"`
		URL    string `json:"browser_download_url"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

// pick sucht im Release das passende Archiv.
func (rel ghRelease) pick(goos, goarch string) int {
	names := make([]string, len(rel.Assets))
	for i, a := range rel.Assets {
		names[i] = a.Name
	}
	return pickAsset(names, goos, goarch)
}

func ghGet(u string) ([]byte, error) {
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "KI-Zentrale/"+version)
	if strings.HasPrefix(u, llamaAPI) {
		req.Header.Set("Accept", "application/vnd.github+json")
		if t := os.Getenv("KIZ_GH_TOKEN"); t != "" { // nur für die Tests auf GitHub, dort ist die Zahl der Anfragen knapp
			req.Header.Set("Authorization", "Bearer "+t)
		}
	}
	resp, err := webClient(15 * time.Second).Do(req)
	if err != nil {
		return nil, fmt.Errorf("GitHub nicht erreichbar: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == 403 || resp.StatusCode == 429 {
		return nil, errors.New("GitHub nimmt gerade keine Anfragen mehr an. Versuch es in einer Stunde noch einmal")
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("GitHub antwortet mit %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 16<<20))
}

var buildTagRe = regexp.MustCompile(`^b\d+$`)

// findLlama sucht die llama.cpp-Fassung für dieses System. Seit August 2026 ist „latest“ eine Version wie v1.2.0
// ohne Programme. Darin liegt nur nightly-tag.txt mit dem Namen des Builds (b13368), der die Programme enthält.
func findLlama(goos, goarch string, minBuild int) (ghRelease, int, error) {
	good := func(rel ghRelease) int {
		if rel.Draft || buildTagRe.MatchString(rel.Tag) && buildNum(rel.Tag) < minBuild {
			return -1
		}
		return rel.pick(goos, goarch)
	}
	get := func(path string, v any) error {
		b, err := ghGet(llamaAPI + path)
		if err != nil {
			return err
		}
		return json.Unmarshal(b, v)
	}
	var rel ghRelease
	first := get("/releases/latest", &rel)
	if first == nil {
		if i := good(rel); i >= 0 {
			return rel, i, nil
		}
		for _, a := range rel.Assets {
			if a.Name != "nightly-tag.txt" {
				continue
			}
			b, err := ghGet(a.URL)
			tag := strings.TrimSpace(string(b))
			if err != nil || !buildTagRe.MatchString(tag) {
				break
			}
			var n ghRelease
			if get("/releases/tags/"+tag, &n) == nil {
				if i := good(n); i >= 0 {
					return n, i, nil
				}
			}
		}
	}
	// Sonst der neueste Build, der schon ein passendes Archiv hat (frische Builds sind anfangs noch leer)
	var list []ghRelease
	if err := get("/releases?per_page=40", &list); err != nil {
		if first != nil {
			err = first
		}
		return rel, -1, err
	}
	for _, n := range list {
		if buildTagRe.MatchString(n.Tag) {
			if i := good(n); i >= 0 {
				return n, i, nil
			}
		}
	}
	return rel, -1, fmt.Errorf("keine passende llama.cpp-Fassung für %s/%s gefunden", goos, goarch)
}

// CheckLatest fragt GitHub nach der passenden llama.cpp-Fassung.
func (r *Runtime) CheckLatest(minBuild int) error {
	if r.fixed != "" {
		return nil
	}
	rel, i, err := findLlama(runtime.GOOS, runtime.GOARCH, minBuild)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.latestTag, r.latestURL, r.latestName, r.latestSum = rel.Tag, rel.Assets[i].URL, rel.Assets[i].Name, rel.Assets[i].Digest
	r.mu.Unlock()
	return nil
}

// otherRe: Fassungen, die eine bestimmte Karte oder Zusatzsoftware brauchen.
var otherRe = regexp.MustCompile(`cuda|cudart|rocm|hip|sycl|openvino|opencl|snapdragon|s390x|xcframework|kleidiai|-ui\.`)

// pickAsset wählt das Release-Archiv: Vulkan für Windows und Linux, Metal (Standard) für den Mac.
func pickAsset(names []string, goos, goarch string) int {
	type pref struct{ must []string }
	var prefs []pref
	arch := "x64"
	if goarch == "arm64" {
		arch = "arm64"
	}
	switch goos {
	case "windows":
		prefs = []pref{{[]string{"bin-win", "vulkan", arch}}, {[]string{"bin-win", "cpu", arch}}}
	case "darwin":
		prefs = []pref{{[]string{"macos", arch}}}
	default:
		prefs = []pref{{[]string{"ubuntu", "vulkan", arch}}, {[]string{"linux", "vulkan", arch}}, {[]string{"ubuntu", arch}}}
	}
	for _, p := range prefs {
		for i, n := range names {
			l := strings.ToLower(n)
			if !(strings.HasSuffix(l, ".zip") || strings.HasSuffix(l, ".tar.gz") || strings.HasSuffix(l, ".tgz")) {
				continue
			}
			if otherRe.MatchString(l) {
				continue
			}
			ok := true
			for _, m := range p.must {
				if !strings.Contains(l, m) {
					ok = false
					break
				}
			}
			if ok {
				return i
			}
		}
	}
	return -1
}

// Ensure sorgt dafür, dass llama.cpp da ist. Aktualisiert wird, wenn die installierte Fassung
// älter als eine Woche ist oder das Modell eine neuere Fassung braucht.
func (r *Runtime) Ensure(minBuild int, progress func(float64)) (string, error) {
	if r.fixed != "" {
		return r.fixed, nil
	}
	r.mu.Lock()
	cur, curAt, latest := r.bin, r.verAt, r.latestTag
	curNum := buildNum(r.ver)
	r.mu.Unlock()

	need := cur == "" || (minBuild > 0 && curNum < minBuild) || (time.Since(curAt) > 7*24*time.Hour && !offline())
	if !need {
		return cur, nil
	}
	if latest == "" || minBuild > 0 && buildNum(latest) < minBuild {
		if err := r.CheckLatest(minBuild); err != nil {
			if cur != "" {
				return cur, nil
			}
			if b := r.Bin(); b != "" {
				return b, nil
			}
			return "", err
		}
	}
	r.mu.Lock()
	latest, u, name, sum := r.latestTag, r.latestURL, r.latestName, r.latestSum
	r.mu.Unlock()
	if cur != "" && buildNum(latest) <= curNum {
		os.Chtimes(filepath.Join(r.dir, r.ver, "version.txt"), time.Now(), time.Now())
		r.mu.Lock()
		r.verAt = time.Now()
		r.mu.Unlock()
		return cur, nil
	}
	err := r.install(latest, u, name, sum, progress)
	if err != nil {
		r.mu.Lock()
		r.err = err.Error()
		r.mu.Unlock()
		if cur != "" {
			return cur, nil
		}
		if b := r.Bin(); b != "" {
			return b, nil
		}
		return "", err
	}
	r.scan()
	return r.Bin(), nil
}

func (r *Runtime) install(tag, u, name, sum string, progress func(float64)) error {
	r.mu.Lock()
	if r.installing {
		r.mu.Unlock()
		return errors.New("llama.cpp wird gerade schon installiert")
	}
	r.installing, r.pct, r.err = true, 0, ""
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.installing = false
		r.mu.Unlock()
	}()

	tmp := filepath.Join(r.dir, "download-"+name)
	defer os.Remove(tmp)
	cl := webClient(15 * time.Minute)
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", "KI-Zentrale/"+version)
	resp, err := cl.Do(req)
	if err != nil {
		return fmt.Errorf("Download von llama.cpp fehlgeschlagen: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("Download von llama.cpp: Antwort %d", resp.StatusCode)
	}
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	total := resp.ContentLength
	var done int64
	buf := make([]byte, 256<<10)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				return werr
			}
			done += int64(n)
			if total > 0 {
				p := float64(done) / float64(total) * 100
				r.mu.Lock()
				r.pct = p
				r.mu.Unlock()
				if progress != nil {
					progress(p)
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			return fmt.Errorf("Download von llama.cpp abgebrochen: %v", rerr)
		}
	}
	f.Close()
	// Erst prüfen, dann auspacken und starten
	if err := pruefeSHA256(tmp, sum); err != nil {
		return fmt.Errorf("llama.cpp: %v", err)
	}

	dest := filepath.Join(r.dir, tag)
	os.RemoveAll(dest)
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	l := strings.ToLower(name)
	if strings.HasSuffix(l, ".zip") {
		err = unzip(tmp, dest)
	} else {
		err = untargz(tmp, dest)
	}
	if err != nil {
		os.RemoveAll(dest)
		return fmt.Errorf("Entpacken fehlgeschlagen: %v", err)
	}
	if findServerBin(dest) == "" {
		os.RemoveAll(dest)
		return errors.New("im llama.cpp-Paket fehlt llama-server")
	}
	return os.WriteFile(filepath.Join(dest, "version.txt"), []byte(tag+"\n"+name+"\n"), 0o644)
}

func safeJoin(dest, name string) (string, error) {
	p := filepath.Join(dest, name)
	rel, err := filepath.Rel(dest, p)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("unsicherer Pfad im Archiv: %s", name)
	}
	return p, nil
}

func unzip(src, dest string) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		p, err := safeJoin(dest, f.Name)
		if err != nil {
			return err
		}
		if f.FileInfo().IsDir() {
			os.MkdirAll(p, 0o755)
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			continue
		}
		os.MkdirAll(filepath.Dir(p), 0o755)
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			rc.Close()
			return err
		}
		_, err = io.Copy(out, rc)
		rc.Close()
		out.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func untargz(src, dest string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	type link struct{ p, name, target string }
	var links []link
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		p, err := safeJoin(dest, h.Name)
		if err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			os.MkdirAll(p, 0o755)
		case tar.TypeReg:
			os.MkdirAll(filepath.Dir(p), 0o755)
			out, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			out.Close()
		case tar.TypeSymlink:
			// Bibliotheken wie libggml.so -> libggml.so.0 werden als Kopie angelegt, wenn das Ziel im Ordner liegt
			if !filepath.IsAbs(h.Linkname) && !strings.Contains(h.Linkname, "..") {
				links = append(links, link{p, h.Linkname, filepath.Join(filepath.Dir(p), h.Linkname)})
			}
		}
	}
	for _, l := range links {
		if err := os.Symlink(l.name, l.p); err != nil {
			if b, e := os.ReadFile(l.target); e == nil {
				os.WriteFile(l.p, b, 0o755)
			}
		}
	}
	return nil
}
