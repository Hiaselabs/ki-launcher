package main

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Discover sucht GGUF-Modelle auf Hugging Face, die nicht im Katalog stehen.
type Discover struct {
	mu    sync.Mutex
	cache map[string]discEntry
}

type discEntry struct {
	at   time.Time
	list []DiscModel
}

type DiscModel struct {
	ID         string  `json:"id"`
	Tag        string  `json:"tag"`
	Downloads  int     `json:"downloads"`
	Likes      int     `json:"likes"`
	TotalB     float64 `json:"totalB"`
	ActiveB    float64 `json:"activeB"`
	Uncensored bool    `json:"uncensored"`
	License    string  `json:"license,omitempty"`
	Created    string  `json:"created,omitempty"`
}

var moeRe = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)B-A(\d+(?:\.\d+)?)B`)
var denseRe = regexp.MustCompile(`(?i)(?:^|[-_ .])(\d+(?:\.\d+)?)B(?:$|[-_ .])`)
var uncRe = regexp.MustCompile(`(?i)uncensored|abliterat|heretic|dolphin|unfiltered`)

// Kein Sprachmodell zum Chatten, oder auf Erotik oder Angriffe spezialisiert.
var skipDiscRe = regexp.MustCompile(`(?i)embed|rerank|vision-only|tts|whisper|asr|audio|music|transcri|mmproj|lora|draft|dflash|imatrix|image|flux|video|wan2|ltx|nsfw|erotic|roleplay|(?:^|[-_/])rp(?:$|[-_])|cyber|offsec|pentest|exploit|malware`)
var okPipe = map[string]bool{"": true, "text-generation": true, "image-text-to-text": true, "any-to-any": true}
var quantRe = regexp.MustCompile(`(?i)[-_.]((?:UD-)?I?Q\d+(?:_[A-Z0-9]+)*)(?:-\d{5}-of-\d{5})?\.gguf$`)

// bestQuant wählt aus den Dateien eine Variante mit rund vier Bit. Leer heißt: nichts Passendes.
func bestQuant(files []string) string {
	have := map[string]bool{}
	for _, f := range files {
		l := strings.ToLower(f)
		if strings.Contains(l, "mmproj") || strings.Contains(l, "mtp-") || strings.Contains(l, "dflash") {
			continue
		}
		if m := quantRe.FindStringSubmatch(f); m != nil {
			have[strings.ToUpper(m[1])] = true
		}
	}
	for _, t := range []string{"Q4_K_M", "UD-Q4_K_XL", "UD-Q4_K_M", "Q4_K_S", "IQ4_XS", "UD-IQ4_XS", "IQ4_NL", "Q4_0", "Q4_K_P", "Q5_K_M", "IQ3_M", "Q3_K_M", "Q8_0"} {
		if have[t] {
			return t
		}
	}
	return ""
}

func parseParams(id string) (total, active float64) {
	name := id
	if i := strings.LastIndex(id, "/"); i >= 0 {
		name = id[i+1:]
	}
	if m := moeRe.FindStringSubmatch(name); m != nil {
		t, _ := strconv.ParseFloat(m[1], 64)
		a, _ := strconv.ParseFloat(m[2], 64)
		return t, a
	}
	if m := denseRe.FindStringSubmatch(name); m != nil {
		t, _ := strconv.ParseFloat(m[1], 64)
		return t, t
	}
	return 0, 0
}

func baseName(id string) string {
	n := strings.ToLower(id)
	if i := strings.LastIndex(n, "/"); i >= 0 {
		n = n[i+1:]
	}
	for _, s := range []string{"-gguf", "_gguf", ".gguf", "-instruct", "-it"} {
		n = strings.ReplaceAll(n, s, "")
	}
	return n
}

type hfModel struct {
	ID        string   `json:"id"`
	Downloads int      `json:"downloads"`
	Likes     int      `json:"likes"`
	Pipeline  string   `json:"pipeline_tag"`
	Created   string   `json:"createdAt"`
	Tags      []string `json:"tags"`
	Gated     any      `json:"gated"`
	Siblings  []struct {
		Name string `json:"rfilename"`
	} `json:"siblings"`
}

var hfAPI = func() string {
	if v := os.Getenv("KIZ_HF_API"); v != "" { // nur für Tests
		return v
	}
	return "https://huggingface.co/api/models"
}()

func hfList(search, sort string) ([]hfModel, error) {
	v := url.Values{"filter": {"gguf"}, "sort": {sort}, "direction": {"-1"}, "limit": {"100"}, "full": {"true"}}
	if search != "" {
		v.Set("search", search)
	}
	req, _ := http.NewRequest("GET", hfAPI+"?"+v.Encode(), nil)
	req.Header.Set("User-Agent", "KI-Zentrale/"+version)
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return nil, errors.New("Hugging Face ist gerade nicht erreichbar")
	}
	defer resp.Body.Close()
	var raw []hfModel
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&raw) != nil {
		return nil, errors.New("Hugging Face antwortet nicht wie erwartet")
	}
	return raw, nil
}

func discKind(k string) string {
	if k == "unc" || k == "all" {
		return k
	}
	return "normal"
}

// Get sucht nach q. kind ist "normal", "unc" (nur unzensierte) oder "all".
func (d *Discover) Get(cat *CatalogSvc, q, kind string) ([]DiscModel, error) {
	if offline() {
		return nil, errors.New("Offline-Modus: Die Suche auf Hugging Face ist aus.")
	}
	q = strings.Join(strings.Fields(q), " ")
	if r := []rune(q); len(r) > 60 {
		q = string(r[:60])
	}
	key := kind + "|" + strings.ToLower(q)
	d.mu.Lock()
	if e, ok := d.cache[key]; ok && time.Since(e.at) < 6*time.Hour {
		d.mu.Unlock()
		return e.list, nil
	}
	d.mu.Unlock()

	type query struct{ search, sort string }
	var qs []query
	if kind != "unc" {
		if q == "" {
			qs = append(qs, query{"", "trendingScore"}, query{"", "downloads"})
		} else {
			qs = append(qs, query{q, "downloads"})
		}
	}
	if kind != "normal" {
		for _, w := range []string{"uncensored", "abliterated"} {
			qs = append(qs, query{strings.TrimSpace(q + " " + w), "downloads"})
		}
	}
	lists, errs := make([][]hfModel, len(qs)), make([]error, len(qs))
	var wg sync.WaitGroup
	for i, x := range qs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lists[i], errs[i] = hfList(x.search, x.sort)
		}()
	}
	wg.Wait()
	var raw []hfModel
	for _, l := range lists {
		raw = append(raw, l...)
	}
	if len(raw) == 0 {
		for _, err := range errs {
			if err != nil {
				return nil, err
			}
		}
	}
	out := pickDisc(raw, cat.Repos(), kind)
	d.mu.Lock()
	if d.cache == nil || len(d.cache) > 200 {
		d.cache = map[string]discEntry{}
	}
	d.cache[key] = discEntry{time.Now(), out}
	d.mu.Unlock()
	return out, nil
}

// pickDisc sortiert aus: nur Sprachmodelle mit bekannter Größe und passender Datei, keine Kopien.
func pickDisc(raw []hfModel, known map[string]bool, kind string) []DiscModel {
	seen := map[string]bool{}
	for r := range known {
		seen[baseName(r)] = true
	}
	out := []DiscModel{}
	sort.SliceStable(raw, func(i, j int) bool { return raw[i].Downloads > raw[j].Downloads })
	for _, m := range raw {
		unc := uncRe.MatchString(m.ID)
		if known[m.ID] || skipDiscRe.MatchString(m.ID) || !okPipe[m.Pipeline] || (kind == "unc" && !unc) || (kind == "normal" && unc) {
			continue
		}
		if g, isBool := m.Gated.(bool); m.Gated != nil && (!isBool || g) {
			continue // braucht ein Konto bei Hugging Face
		}
		b := baseName(m.ID)
		t, a := parseParams(m.ID)
		if seen[b] || t <= 0 || t > 1500 {
			continue
		}
		files := make([]string, len(m.Siblings))
		for i, s := range m.Siblings {
			files[i] = s.Name
		}
		tag := bestQuant(files)
		if tag == "" {
			continue
		}
		seen[b] = true
		x := DiscModel{ID: m.ID, Tag: tag, Downloads: m.Downloads, Likes: m.Likes, TotalB: t, ActiveB: a, Uncensored: unc}
		if len(m.Created) >= 7 {
			x.Created = m.Created[:7]
		}
		for _, g := range m.Tags {
			if l, ok := strings.CutPrefix(g, "license:"); ok {
				x.License = l
			}
		}
		out = append(out, x)
	}
	return out
}
