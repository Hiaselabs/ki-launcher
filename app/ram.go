package main

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// modelBytes zählt, was vom gewählten Modell schon auf der Platte liegt: fertige Dateien der Variante
// und Teile, an denen seit since geladen wird. Reste anderer Varianten zählen nicht mit.
// partial heißt: Es gibt noch einen unfertigen Teil.
func modelBytes(dir, repo, tag string, vision bool, since time.Time) (n int64, partial bool) {
	seen := map[string]bool{}
	add := func(p string, fi os.FileInfo) {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		if !seen[p] {
			seen[p] = true
			n += fi.Size()
		}
	}
	since = since.Add(-2 * time.Second)
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if k, _ := localKey(e.Name() + map[bool]string{true: "/x"}[e.IsDir()]); !repoMatchesKey(repo, k) {
			continue
		}
		filepath.Walk(filepath.Join(dir, e.Name()), func(p string, _ os.FileInfo, err error) error {
			if err != nil {
				return nil
			}
			fi, err := os.Stat(p) // folgt Verweisen
			if err != nil || !fi.Mode().IsRegular() {
				return nil
			}
			l := strings.ToLower(filepath.Base(p))
			switch {
			case partRe.MatchString(l):
				if fi.ModTime().After(since) {
					partial = true
					add(p, fi)
				}
			case strings.HasSuffix(l, ".gguf"):
				if proj := strings.Contains(l, "mmproj"); proj && vision || !proj && strings.Contains(l, strings.ToLower(tag)) {
					add(p, fi)
				}
			case fi.Size() > 1<<20 && fi.ModTime().After(since):
				add(p, fi) // gerade fertig geworden, der Verweis kommt erst zum Schluss
			}
			return nil
		})
	}
	return n, partial
}

// loadPct schätzt, wie viel vom Modell schon im RAM ist. llama.cpp blendet die Datei ein und kopiert
// sie teilweise um; beides wächst gleichzeitig, deshalb zählt das Größere von beidem.
func loadPct(rss, anon, model int64) float64 {
	if model <= 0 {
		return 0
	}
	p := float64(max(rss-anon, anon)) / float64(model) * 100
	return min(99, max(0, p))
}

// mem liefert den RAM des laufenden Modells in GiB: gesamt und den Teil, den das System nicht zurückholen kann.
func (s *Server) mem() (rss, anon int64) {
	s.mu.Lock()
	c := s.cmd
	if c == nil || c.Process == nil {
		s.mu.Unlock()
		return 0, 0
	}
	if time.Since(s.memAt) < 900*time.Millisecond {
		defer s.mu.Unlock()
		return s.memRSS, s.memAnon
	}
	pid := c.Process.Pid
	s.mu.Unlock()
	rss, anon = procMem(pid)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.memRSS, s.memAnon, s.memAt = rss, anon, time.Now()
	return
}
