package main

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type LocalModel struct {
	Key     string   `json:"key"`
	Name    string   `json:"name"`
	SizeGB  float64  `json:"sizeGB"`
	Files   []string `json:"files"`
	Partial bool     `json:"partial"` // Download nicht fertig
}

var flatRe = regexp.MustCompile(`(?i)^(.+?-gguf)_`)

// localKey ordnet eine Datei im Modellordner einem Modell zu. llama.cpp legt Dateien entweder im
// Hugging-Face-Format (models--org--repo/…) oder flach (org_repo_datei.gguf) ab.
func localKey(rel string) (key, name string) {
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) > 1 && strings.HasPrefix(parts[0], "models--") {
		k := parts[0]
		return k, strings.Replace(strings.TrimPrefix(k, "models--"), "--", "/", 1)
	}
	base := parts[len(parts)-1]
	if m := flatRe.FindStringSubmatch(base); m != nil {
		return m[1], strings.Replace(m[1], "_", "/", 1)
	}
	if len(parts) > 1 {
		return parts[0], parts[0]
	}
	n := strings.TrimSuffix(strings.TrimSuffix(base, ".downloadInProgress"), filepath.Ext(base))
	return n, n
}

var partRe = regexp.MustCompile(`(?i)\.(downloadInProgress|incomplete|part|tmp)$`)

func localModels(dir string) []LocalModel {
	sizes := map[string]*LocalModel{}
	filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		k, n := localKey(rel)
		if sizes[k] == nil {
			sizes[k] = &LocalModel{Key: k, Name: n, Files: []string{}}
		}
		// fertige Modelldateien (im Hugging-Face-Format sind das Verweise in snapshots/)
		if strings.HasSuffix(strings.ToLower(fi.Name()), ".gguf") {
			sizes[k].Files = append(sizes[k].Files, fi.Name())
		}
		if partRe.MatchString(fi.Name()) {
			sizes[k].Partial = true
		}
		if fi.Mode().IsRegular() {
			sizes[k].SizeGB += float64(fi.Size()) / 1e9
		}
		return nil
	})
	out := []LocalModel{}
	for _, m := range sizes {
		if m.SizeGB >= 0.05 || (m.Partial && m.SizeGB >= 0.001) {
			m.SizeGB = round2(m.SizeGB)
			out = append(out, *m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SizeGB > out[j].SizeGB })
	return out
}

func repoMatchesKey(repo, key string) bool {
	if repo == "" {
		return false
	}
	r := strings.ToLower(repo)
	k := strings.ToLower(key)
	return k == "models--"+strings.Replace(r, "/", "--", 1) || k == strings.Replace(r, "/", "_", 1)
}

func deleteLocal(dir, key, running string) error {
	if key == "" || strings.ContainsAny(key, `/\:`) || strings.Contains(key, "..") {
		return errors.New("Ungültiger Eintrag.")
	}
	if key == "*" { // alles löschen
		if running != "" {
			return errors.New("Es läuft gerade ein Modell. Stoppe es zuerst.")
		}
		if err := os.RemoveAll(dir); err != nil {
			return errors.New("Nicht alles ließ sich löschen.")
		}
		return os.MkdirAll(dir, 0o755)
	}
	if repoMatchesKey(running, key) {
		return errors.New("Dieses Modell läuft gerade. Stoppe es zuerst.")
	}
	p := filepath.Join(dir, key)
	if fi, err := os.Stat(p); err == nil && fi.IsDir() {
		return os.RemoveAll(p)
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	n := 0
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		if k, _ := localKey(e.Name()); k == key {
			if err := os.Remove(filepath.Join(dir, e.Name())); err == nil {
				n++
			}
		}
	}
	if n == 0 {
		return errors.New("Nichts zum Löschen gefunden.")
	}
	return nil
}
