package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// So sehen die Archive eines llama.cpp-Builds aus (Namen aus release-publish.yml).
func assets(tag string) string {
	var out []string
	for _, n := range []string{"cudart-llama-%s-bin-ubuntu-cuda-12-x64.tar.gz", "cudart-llama-bin-win-cuda-12-x64.zip", "llama-%s-bin-android-arm64.tar.gz",
		"llama-%s-bin-macos-arm64.tar.gz", "llama-%s-bin-macos-x64.tar.gz", "llama-%s-bin-ubuntu-cuda-12-x64.tar.gz", "llama-%s-bin-ubuntu-rocm-x64.tar.gz",
		"llama-%s-bin-ubuntu-vulkan-arm64.tar.gz", "llama-%s-bin-ubuntu-vulkan-x64.tar.gz", "llama-%s-bin-ubuntu-x64.tar.gz", "llama-%s-bin-win-cpu-arm64.zip",
		"llama-%s-bin-win-cpu-x64.zip", "llama-%s-bin-win-cuda-12-x64.zip", "llama-%s-bin-win-rocm-10-x64.zip", "llama-%s-bin-win-vulkan-arm64.zip",
		"llama-%s-bin-win-vulkan-x64.zip", "llama-%s-ui.tar.gz", "llama-%s-xcframework.zip"} {
		if strings.Contains(n, "%s") {
			n = fmt.Sprintf(n, tag)
		}
		out = append(out, fmt.Sprintf(`{"name":%q,"browser_download_url":"https://x/%s"}`, n, n))
	}
	return `{"tag_name":"` + tag + `","assets":[` + strings.Join(out, ",") + `]}`
}

func TestLlamaFinden(t *testing.T) {
	pointer := "b13368\n"
	var base string
	mux := http.NewServeMux()
	mux.HandleFunc("/releases/latest", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"tag_name":"v1.2.0","assets":[{"name":"nightly-tag.txt","browser_download_url":"%s/datei"}]}`, base)
	})
	mux.HandleFunc("/datei", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, pointer) })
	mux.HandleFunc("/releases/tags/b13368", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, assets("b13368")) })
	mux.HandleFunc("/releases", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"tag_name":"b13700","assets":[]},`+assets("b13690")+`,{"tag_name":"v1.2.0","assets":[]}]`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	old := llamaAPI
	llamaAPI, base = srv.URL, srv.URL
	defer func() { llamaAPI = old }()

	for _, c := range []struct {
		os, arch string
		min      int
		want     string
	}{
		{"windows", "amd64", 0, "llama-b13368-bin-win-vulkan-x64.zip"},
		{"windows", "arm64", 0, "llama-b13368-bin-win-vulkan-arm64.zip"},
		{"linux", "amd64", 0, "llama-b13368-bin-ubuntu-vulkan-x64.tar.gz"},
		{"linux", "arm64", 0, "llama-b13368-bin-ubuntu-vulkan-arm64.tar.gz"},
		{"darwin", "arm64", 0, "llama-b13368-bin-macos-arm64.tar.gz"},
		{"darwin", "amd64", 0, "llama-b13368-bin-macos-x64.tar.gz"},
		{"windows", "amd64", 13500, "llama-b13690-bin-win-vulkan-x64.zip"}, // Modell braucht eine neuere Fassung
	} {
		rel, i, err := findLlama(c.os, c.arch, c.min)
		if err != nil || rel.Assets[i].Name != c.want {
			t.Errorf("%s/%s: %v %v, erwartet %s", c.os, c.arch, i, err, c.want)
		}
	}
	pointer = "kaputt"
	if rel, i, err := findLlama("windows", "amd64", 0); err != nil || rel.Tag != "b13690" || i < 0 {
		t.Errorf("ohne Wegweiser: %s %v", rel.Tag, err)
	}
	if _, _, err := findLlama("plan9", "mips", 99999); err == nil {
		t.Error("unbekanntes System gefunden")
	}
}
