// Testmodell ersetzt llama-server im Android-Test. Es lädt nichts und antwortet mit festem Text.
// Wie das echte llama-server startet es den HTTP-Dienst sofort und meldet 503, bis das Modell bereit ist.
// Mit der Datei „LANGSAM“ im Modellordner schreibt es vorher zehn Sekunden lang einen Download.
// Liegt im Modellordner eine Datei „HAENGT“, bleibt es beim Laden stehen wie ein Modell ohne genug RAM.
package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"time"
)

func main() {
	port, dir := "8091", os.Getenv("LLAMA_CACHE")
	for i, a := range os.Args {
		if a == "--list-devices" {
			fmt.Println("Available devices:")
			return
		}
		if a == "--help" {
			fmt.Println("--load-mode")
			return
		}
		if a == "--port" && i+1 < len(os.Args) {
			port = os.Args[i+1]
		}
	}
	var ready atomic.Bool
	http.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		if !ready.Load() {
			w.WriteHeader(503)
			return
		}
		fmt.Fprint(w, `{"status":"ok"}`)
	})
	ended := make(chan error, 1)
	go func() { ended <- http.ListenAndServe("127.0.0.1:"+port, nil) }()
	fmt.Println("srv llama_server: initializing ...", os.Args[1:])
	if _, err := os.Stat(filepath.Join(dir, "LANGSAM")); err == nil {
		b := filepath.Join(dir, "models--test--Modell-GGUF", "blobs")
		os.MkdirAll(b, 0o755)
		if f, err := os.Create(filepath.Join(b, "x.downloadInProgress")); err == nil {
			for i := 0; i < 20; i++ {
				f.Write(make([]byte, 5_000_000))
				time.Sleep(500 * time.Millisecond)
			}
			f.Close()
			os.Rename(f.Name(), filepath.Join(b, "x"))
		}
	}
	fmt.Println("srv load_model: loading model 'Testmodell'")
	if _, err := os.Stat(filepath.Join(dir, "HAENGT")); err == nil {
		time.Sleep(time.Hour)
	}
	ram := make([]byte, 90_000_000)
	for i := range ram {
		ram[i] = 1
	}
	defer runtime.KeepAlive(ram)
	http.HandleFunc("/props", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"modalities":{"vision":true}}`) })
	http.HandleFunc("/completion", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"timings":{"predicted_per_second":10.4,"prompt_per_second":36}}`)
	})
	http.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Servus aus dem Testmodell.\"}}]}\n\ndata: [DONE]\n\n")
	})
	ready.Store(true)
	fmt.Println(<-ended)
}
