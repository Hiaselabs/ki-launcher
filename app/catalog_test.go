package main

import (
	"encoding/json"
	"testing"
)

// Modelle ohne Filter: eigene Liste, kompletter Eintrag, keine doppelten IDs, Repos und Mindestversion bekannt.
func TestKatalogOhneFilter(t *testing.T) {
	c := NewCatalog(t.TempDir())
	var cat struct {
		Local, Uncensored []struct {
			ID     string
			Name   string
			Source string
			Quants []struct {
				Tag, Repo     string
				RamGB, DiskGB float64
			}
		}
	}
	if err := json.Unmarshal(c.Raw(), &cat); err != nil {
		t.Fatal(err)
	}
	if len(cat.Uncensored) == 0 {
		t.Fatal("Liste fehlt")
	}
	ids, repos := map[string]bool{}, c.Repos()
	for _, m := range cat.Local {
		ids[m.ID] = true
	}
	for _, m := range cat.Uncensored {
		if ids[m.ID] {
			t.Errorf("ID doppelt: %s", m.ID)
		}
		ids[m.ID] = true
		if len(m.Quants) == 0 {
			t.Errorf("%s: keine Variante", m.ID)
		}
		for _, q := range m.Quants {
			if q.Tag == "" || q.RamGB <= 0 || q.DiskGB < q.RamGB || !repos[q.Repo] || m.Source != "https://huggingface.co/"+q.Repo {
				t.Errorf("%s: Variante unvollständig: %+v", m.ID, q)
			}
		}
	}
	if c.MinBuild("unc-qwen4-35b") < 12969 {
		t.Error("Mindestversion für Modelle ohne Filter wird nicht gelesen")
	}
}
