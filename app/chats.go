package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"
)

// Chats speichert Gespräche als einzelne Dateien auf dem Gerät. Jedes gekoppelte Gerät hat
// seinen eigenen Ordner und sieht nur die eigenen Chats. Private Chats kommen hier nie an.
type Chats struct {
	mu  sync.Mutex
	dir string
}

type ChatMeta struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Model   string `json:"model,omitempty"`
	Updated string `json:"updated"`
	Count   int    `json:"count"`
}

type Chat struct {
	ChatMeta
	Msgs json.RawMessage `json:"msgs"`
}

func NewChats(dir string) *Chats { return &Chats{dir: dir} }

var chatIDRe = regexp.MustCompile(`^[a-z0-9]{6,32}$`)

func (c *Chats) index(owner string) map[string]ChatMeta {
	idx := map[string]ChatMeta{}
	d := filepath.Join(c.dir, owner)
	if b, err := os.ReadFile(filepath.Join(d, "index.json")); err == nil && json.Unmarshal(b, &idx) == nil {
		return idx
	}
	// Verzeichnis fehlt oder ist kaputt: aus den Dateien neu aufbauen
	idx = map[string]ChatMeta{}
	files, _ := filepath.Glob(filepath.Join(d, "c-*.json"))
	for _, f := range files {
		var ch Chat
		if b, err := os.ReadFile(f); err == nil && json.Unmarshal(b, &ch) == nil && chatIDRe.MatchString(ch.ID) {
			idx[ch.ID] = ch.ChatMeta
		}
	}
	return idx
}

func writeAtomic(p string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.WriteFile(p+".tmp", b, 0o600); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

func (c *Chats) List(owner string) []ChatMeta {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := []ChatMeta{}
	for _, m := range c.index(owner) {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Updated > out[j].Updated })
	return out
}

func (c *Chats) file(owner, id string) string {
	return filepath.Join(c.dir, owner, "c-"+id+".json")
}

func (c *Chats) Get(owner, id string) (*Chat, error) {
	if !chatIDRe.MatchString(id) {
		return nil, errors.New("Ungültiger Chat.")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	b, err := os.ReadFile(c.file(owner, id))
	if err != nil {
		return nil, errors.New("Diesen Chat gibt es nicht mehr.")
	}
	var ch Chat
	if json.Unmarshal(b, &ch) != nil {
		return nil, errors.New("Der Chat ist beschädigt und lässt sich nicht öffnen.")
	}
	return &ch, nil
}

func (c *Chats) Save(owner string, ch Chat) error {
	var list []json.RawMessage
	if !chatIDRe.MatchString(ch.ID) || json.Unmarshal(ch.Msgs, &list) != nil {
		return errors.New("Ungültiger Chat.")
	}
	if r := []rune(ch.Title); len(r) > 120 {
		ch.Title = string(r[:120])
	}
	ch.Count = len(list)
	ch.Updated = time.Now().UTC().Format(time.RFC3339)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.MkdirAll(filepath.Join(c.dir, owner), 0o700); err != nil {
		return err
	}
	idx := c.index(owner)
	if err := writeAtomic(c.file(owner, ch.ID), ch); err != nil {
		return errors.New("Der Chat ließ sich nicht speichern. Ist noch Speicher frei?")
	}
	idx[ch.ID] = ch.ChatMeta
	return writeAtomic(filepath.Join(c.dir, owner, "index.json"), idx)
}

// Delete löscht einen Chat, mit id "*" alle dieses Geräts.
func (c *Chats) Delete(owner, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if id == "*" {
		return os.RemoveAll(filepath.Join(c.dir, owner))
	}
	if !chatIDRe.MatchString(id) {
		return errors.New("Ungültiger Chat.")
	}
	idx := c.index(owner)
	delete(idx, id)
	if err := os.Remove(c.file(owner, id)); err != nil && !os.IsNotExist(err) {
		return errors.New("Der Chat ließ sich nicht löschen.")
	}
	if _, err := os.Stat(filepath.Join(c.dir, owner)); err != nil {
		return nil
	}
	return writeAtomic(filepath.Join(c.dir, owner, "index.json"), idx)
}

func (a *App) apiChats(w http.ResponseWriter, r *http.Request) {
	own := a.chatOwner(r)
	if id := r.URL.Query().Get("id"); id != "" {
		ch, err := a.chats.Get(own, id)
		if err != nil {
			writeJSON(w, 404, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, 200, ch)
		return
	}
	writeJSON(w, 200, map[string]any{"chats": a.chats.List(own)})
}

func (a *App) apiChatSave(w http.ResponseWriter, r *http.Request) {
	var ch Chat
	if !readJSON(w, r, &ch) {
		return
	}
	if err := a.chats.Save(a.chatOwner(r), ch); err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (a *App) apiChatDelete(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID string `json:"id"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := a.chats.Delete(a.chatOwner(r), req.ID); err != nil {
		writeJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}
