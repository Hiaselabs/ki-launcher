package main

import (
	"encoding/json"
	"os"
	"sync"
)

type State struct {
	Settings   map[string]any      `json:"settings"`
	Calib      []map[string]any    `json:"calib"`
	Snap       map[string]any      `json:"snap"`
	LAN        bool                `json:"lan"`
	LastDir    string              `json:"lastDir"`
	Recent     []string            `json:"recent"`
	PairCode   string              `json:"pairCode"`
	PairCodeAt string              `json:"pairCodeAt"`
	Devices    []PairedDevice      `json:"devices"`
	Offline    bool                `json:"offline"`
	Wiki       map[string]WikiMeta `json:"wiki,omitempty"`
	Yolo       bool                `json:"yolo,omitempty"`       // Befehle des Agents laufen ohne Schutzraum
	SchutzNetz bool                `json:"schutzNetz,omitempty"` // Internet im Schutzraum erlaubt
	Failed     map[string]string   `json:"failed,omitempty"`     // Repo:Variante → warum der letzte Start scheiterte
}

type Store struct {
	mu   sync.Mutex
	path string
	s    State
}

func NewStore(path string) *Store {
	st := &Store{path: path}
	if b, err := os.ReadFile(path); err == nil {
		json.Unmarshal(b, &st.s)
	}
	if st.s.Calib == nil {
		st.s.Calib = []map[string]any{}
	}
	return st
}

// Get liefert eine Kopie des Zustands.
func (st *Store) Get() State {
	st.mu.Lock()
	defer st.mu.Unlock()
	c := st.s
	c.Calib = append([]map[string]any{}, st.s.Calib...)
	c.Failed = map[string]string{}
	for k, v := range st.s.Failed {
		c.Failed[k] = v
	}
	// Echte Kopien: Update ändert diese Listen an Ort und Stelle, während andere Anfragen noch lesen.
	c.Devices = append([]PairedDevice{}, st.s.Devices...)
	c.Recent = append([]string{}, st.s.Recent...)
	c.Wiki = map[string]WikiMeta{}
	for k, v := range st.s.Wiki {
		c.Wiki[k] = v
	}
	return c
}

func (st *Store) Update(f func(*State)) {
	st.mu.Lock()
	defer st.mu.Unlock()
	f(&st.s)
	if len(st.s.Calib) > 200 {
		st.s.Calib = st.s.Calib[len(st.s.Calib)-200:]
	}
	b, _ := json.MarshalIndent(st.s, "", "  ")
	tmp := st.path + ".tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		os.Rename(tmp, st.path)
	}
}

// WikiMetas liefert eine Kopie der angefangenen Wikipedia-Downloads.
func (st *Store) WikiMetas() map[string]WikiMeta {
	st.mu.Lock()
	defer st.mu.Unlock()
	out := map[string]WikiMeta{}
	for k, v := range st.s.Wiki {
		out[k] = v
	}
	return out
}
