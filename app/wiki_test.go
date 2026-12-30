package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestKiwixPaketeVollstaendig(t *testing.T) {
	hex64 := regexp.MustCompile(`^[0-9a-f]{64}$`)
	summen := map[string]bool{}
	for sys, plat := range kiwixSysteme {
		p, ok := kiwixPakete[plat]
		if !ok {
			t.Errorf("%s: kein Paket", sys)
			continue
		}
		ext := ".tar.gz"
		if strings.HasPrefix(sys, "windows") {
			ext = ".zip"
		}
		if p.datei != "kiwix-tools_"+plat+"-"+kiwixVersion+ext || !hex64.MatchString(p.sha256) {
			t.Errorf("%s: %+v passt nicht", sys, p)
		}
		summen[p.sha256] = true
	}
	if len(summen) != 5 || len(kiwixPakete) != 5 {
		t.Errorf("%d verschiedene Prüfsummen, %d Pakete, erwartet je 5", len(summen), len(kiwixPakete))
	}
}

func kiwixPaketBauen(inhalt string) []byte {
	var b bytes.Buffer
	n := exeName("kiwix-serve")
	if strings.HasSuffix(n, ".exe") {
		z := zip.NewWriter(&b)
		f, _ := z.Create("kiwix-tools/" + n)
		f.Write([]byte(inhalt))
		z.Close()
		return b.Bytes()
	}
	g := gzip.NewWriter(&b)
	tw := tar.NewWriter(g)
	tw.WriteHeader(&tar.Header{Name: "kiwix-tools/" + n, Mode: 0o755, Size: int64(len(inhalt)), Typeflag: tar.TypeReg})
	tw.Write([]byte(inhalt))
	tw.Close()
	g.Close()
	return b.Bytes()
}

func TestKiwixNurMitPassenderPruefsumme(t *testing.T) {
	t.Setenv("PATH", t.TempDir()) // ein installiertes kiwix-serve würde den Test verfälschen
	gut := kiwixPaketBauen("echt")
	antwort, status := gut, 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		w.Write(antwort)
	}))
	defer srv.Close()
	name := "test.tar.gz"
	if strings.HasSuffix(exeName("x"), ".exe") {
		name = "test.zip"
	}
	h := sha256.Sum256(gut)
	alteQ, altP := kiwixQuelle, kiwixPakete
	kiwixQuelle, kiwixPakete = srv.URL+"/", map[string]kiwixPaket{"test": {name, hex.EncodeToString(h[:])}, "ohne": {name, ""}}
	defer func() { kiwixQuelle, kiwixPakete = alteQ, altP }()
	lies := func(dir string) string {
		b, _ := os.ReadFile(filepath.Join(dir, exeName("kiwix-serve")))
		return string(b)
	}

	dir := t.TempDir()
	antwort = kiwixPaketBauen("verändert")
	if _, err := kiwixHolen(dir, "test", false); !errors.Is(err, errKiwixSumme) || lies(dir) != "" {
		t.Fatalf("falsche Prüfsumme: err=%v, Datei %q", err, lies(dir))
	}
	antwort = gut
	if _, err := kiwixHolen(dir, "ohne", false); !errors.Is(err, errKiwixSumme) || lies(dir) != "" {
		t.Fatalf("fehlende Prüfsumme: err=%v, Datei %q", err, lies(dir))
	}
	if _, err := kiwixHolen(dir, "gibt-es-nicht", false); err == nil {
		t.Fatal("unbekanntes System angenommen")
	}
	if _, err := kiwixHolen(dir, "test", false); err != nil || lies(dir) != "echt" {
		t.Fatalf("richtiges Paket abgelehnt: %v, Datei %q", err, lies(dir))
	}
	status = 500 // ab jetzt darf nichts mehr geladen werden
	if _, err := kiwixHolen(dir, "test", false); err != nil {
		t.Fatalf("geprüfte Fassung wird nicht wiederverwendet: %v", err)
	}

	// Programm einer älteren KI-Zentrale ohne Prüfung: wird ersetzt, läuft ohne Netz aber weiter
	alt := t.TempDir()
	os.WriteFile(filepath.Join(alt, exeName("kiwix-serve")), []byte("alt"), 0o755)
	if _, err := kiwixHolen(alt, "test", true); err != nil || lies(alt) != "alt" {
		t.Fatal("offline muss die alte Fassung weiterlaufen", err)
	}
	if _, err := kiwixHolen(alt, "test", false); err != nil || lies(alt) != "alt" {
		t.Fatal("bei Serverfehler muss die alte Fassung weiterlaufen", err)
	}
	status = 200
	if _, err := kiwixHolen(alt, "test", false); err != nil || lies(alt) != "echt" {
		t.Fatal("alte Fassung nicht ersetzt", err, lies(alt))
	}
}
