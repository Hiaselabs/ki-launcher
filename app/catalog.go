package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Der Katalog liegt im GitHub-Repo und wird bei jedem Start neu geholt.
// So kommen neue Modelle dazu, ohne dass das Programm aktualisiert werden muss.
const catalogURL = "https://raw.githubusercontent.com/Hiaselabs/ki-launcher/main/catalog/models.json"

type CatalogSvc struct {
	mu     sync.Mutex
	raw    []byte
	ver    string
	source string
	cache  string
}

func catVersion(b []byte) (string, bool) {
	var c struct {
		Version string            `json:"version"`
		Local   []json.RawMessage `json:"local"`
		Cloud   []json.RawMessage `json:"cloud"`
		Gpus    []json.RawMessage `json:"gpus"`
		Tasks   []json.RawMessage `json:"tasks"`
	}
	if json.Unmarshal(b, &c) != nil || len(c.Local) == 0 || len(c.Gpus) == 0 || len(c.Tasks) == 0 {
		return "", false
	}
	return c.Version, true
}

func NewCatalog(dataDir string) *CatalogSvc {
	emb, _ := webFS.ReadFile("web/models.json")
	c := &CatalogSvc{raw: emb, source: "im Programm eingebaut", cache: filepath.Join(dataDir, "catalog-cache.json")}
	c.ver, _ = catVersion(emb)
	if b, err := os.ReadFile(c.cache); err == nil {
		if v, ok := catVersion(b); ok && v >= c.ver {
			c.raw, c.ver = b, v
			if fi, err := os.Stat(c.cache); err == nil {
				c.source = "zuletzt von GitHub geladen am " + fi.ModTime().Format("02.01.2006")
			}
		}
	}
	return c
}

func (c *CatalogSvc) Refresh(force bool) {
	cl := &http.Client{Timeout: 8 * time.Second}
	req, _ := http.NewRequest("GET", catalogURL+fmt.Sprintf("?t=%d", time.Now().Unix()/600), nil)
	req.Header.Set("User-Agent", "KI-Zentrale/"+version)
	resp, err := cl.Do(req)
	if err != nil {
		logf("Listen", "warn", "Modellliste: GitHub nicht erreichbar, nehme den Stand vom %s", c.Version())
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		logf("Listen", "warn", "Modellliste: GitHub antwortet mit %s", resp.Status)
		return
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return
	}
	v, ok := catVersion(b)
	if !ok {
		logf("Listen", "fehler", "Modellliste von GitHub ist nicht lesbar")
		return
	}
	logf("Listen", "ok", "Modellliste geprüft, Stand %s", v)
	c.mu.Lock()
	defer c.mu.Unlock()
	if v >= c.ver || force {
		c.raw, c.ver = b, v
		c.source = "GitHub, geladen um " + time.Now().Format("15:04") + " Uhr"
		os.WriteFile(c.cache, b, 0o644)
	}
}

func (c *CatalogSvc) Version() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ver
}

func (c *CatalogSvc) Raw() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.raw
}

// JSON liefert den Katalog mit der Herkunft im Feld _source.
func (c *CatalogSvc) JSON() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	var m map[string]any
	if json.Unmarshal(c.raw, &m) != nil {
		return c.raw
	}
	m["_source"] = c.source
	b, _ := json.Marshal(m)
	return b
}

// catModel sind die Felder eines Katalogmodells, die das Programm selbst braucht.
type catModel struct {
	ID       string `json:"id"`
	MinBuild int    `json:"minBuild"`
	Quants   []struct {
		Repo string `json:"repo"`
	} `json:"quants"`
}

// models liefert alle Katalogmodelle, auch die ohne Filter. Die stehen in einer eigenen Liste
// (Feld uncensored), damit ältere Programmversionen sie nicht als normale Modelle empfehlen.
func (c *CatalogSvc) models() (list []catModel, runtimeMin int) {
	var cat struct {
		RuntimeMin int        `json:"runtimeMin"`
		Local      []catModel `json:"local"`
		Uncensored []catModel `json:"uncensored"`
	}
	json.Unmarshal(c.Raw(), &cat)
	return append(cat.Local, cat.Uncensored...), cat.RuntimeMin
}

// Repos liefert alle Repos aus dem Katalog (für die Entdecken-Liste).
func (c *CatalogSvc) Repos() map[string]bool {
	list, _ := c.models()
	out := map[string]bool{}
	for _, m := range list {
		for _, q := range m.Quants {
			out[q.Repo] = true
		}
	}
	return out
}

// MinBuild liefert die llama.cpp-Fassung, die ein Modell mindestens braucht (Feld minBuild im Katalog).
func (c *CatalogSvc) MinBuild(id string) int {
	list, n := c.models()
	for _, m := range list {
		if m.ID == id && m.MinBuild > n {
			n = m.MinBuild
		}
	}
	return n
}
