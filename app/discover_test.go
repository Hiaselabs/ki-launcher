package main

import (
	"encoding/json"
	"testing"
)

const hfBeispiel = `[
 {"id":"AtomicChat/LFM3-1.7B-Uncensored-GGUF","downloads":388557,"gated":false,"pipeline_tag":"text-generation","createdAt":"2026-10-27T18:33:25.000Z","tags":["gguf","license:other"],"siblings":[{"rfilename":".gitattributes"},{"rfilename":"LFM3-1.7B-Uncensored-AD-Q4_K_M.gguf"},{"rfilename":"LFM3-1.7B-Uncensored-AD-Q6_K.gguf"}]},
 {"id":"mradermacher/LFM3-1.7B-Uncensored-GGUF","downloads":2378,"siblings":[{"rfilename":"LFM3-1.7B-Uncensored.Q4_K_M.gguf"}]},
 {"id":"x/Tiny-3B-NSFW-Uncensored-GGUF","downloads":9,"siblings":[{"rfilename":"a-Q4_K_M.gguf"}]},
 {"id":"x/Cyber-3B-Uncensored-GGUF","downloads":9,"siblings":[{"rfilename":"a-Q4_K_M.gguf"}]},
 {"id":"x/Bild-3B-Uncensored-GGUF","downloads":9,"pipeline_tag":"text-to-image","siblings":[{"rfilename":"a-Q4_K_M.gguf"}]},
 {"id":"x/Gesperrt-3B-Uncensored-GGUF","downloads":9,"gated":"manual","siblings":[{"rfilename":"a-Q4_K_M.gguf"}]},
 {"id":"x/Leer-3B-Uncensored-GGUF","downloads":9,"siblings":[{"rfilename":"mmproj-a-Q8_0.gguf"}]},
 {"id":"x/Normal-4B-GGUF","downloads":9000,"siblings":[{"rfilename":"Normal-4B-UD-Q4_K_XL.gguf"}]},
 {"id":"x/Gross-35B-A3B-abliterated-GGUF","downloads":7,"siblings":[{"rfilename":"q/Gross-IQ4_XS-00001-of-00002.gguf"}]}
]`

func TestHuggingFaceAuswahl(t *testing.T) {
	var raw []hfModel
	if err := json.Unmarshal([]byte(hfBeispiel), &raw); err != nil {
		t.Fatal(err)
	}
	ids := func(kind string, known map[string]bool) (l []string) {
		for _, m := range pickDisc(raw, known, kind) {
			l = append(l, m.ID+":"+m.Tag)
		}
		return
	}
	gleich := func(name string, got []string, want ...string) {
		if len(got) != len(want) {
			t.Fatalf("%s: %v, erwartet %v", name, got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("%s: %v, erwartet %v", name, got, want)
			}
		}
	}
	lfm, gross, normal := "AtomicChat/LFM3-1.7B-Uncensored-GGUF:Q4_K_M", "x/Gross-35B-A3B-abliterated-GGUF:IQ4_XS", "x/Normal-4B-GGUF:UD-Q4_K_XL"
	gleich("unzensiert", ids("unc", nil), lfm, gross)
	gleich("normal", ids("normal", nil), normal)
	gleich("alle", ids("all", nil), lfm, normal, gross)
	gleich("im Katalog", ids("unc", map[string]bool{"AtomicChat/LFM3-1.7B-Uncensored-GGUF": true}), gross)
	if m := pickDisc(raw, nil, "unc")[1]; m.TotalB != 35 || m.ActiveB != 3 || !m.Uncensored {
		t.Errorf("Größe: %+v", m)
	}
}
