// Testmodell ersetzt llama-server im Android-Test. Es lädt nichts und antwortet mit festem Text.
// Liegt im Modellordner eine Datei „HAENGT“, bleibt es beim Laden stehen wie ein Modell ohne genug RAM.
package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

func main() {
	port, dir := "8091", os.Getenv("LLAMA_CACHE")
	for i, a := range os.Args {
		if a == "--port" && i+1 < len(os.Args) {
			port = os.Args[i+1]
		}
	}
	fmt.Println("srv llama_server: initializing ...", os.Args[1:])
	if _, err := os.Stat(filepath.Join(dir, "HAENGT")); err == nil {
		fmt.Println("common_params: verbosity = 3")
		time.Sleep(time.Hour)
	}
	fmt.Println("load_tensors: Testmodell")
	http.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"status":"ok"}`) })
	http.HandleFunc("/props", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"modalities":{"vision":true}}`) })
	http.HandleFunc("/completion", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"timings":{"predicted_per_second":10.4,"prompt_per_second":36}}`)
	})
	http.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Servus aus dem Testmodell.\"}}]}\n\ndata: [DONE]\n\n")
	})
	fmt.Println(http.ListenAndServe("127.0.0.1:"+port, nil))
}
