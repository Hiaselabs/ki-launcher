package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func tgz(name, body string) []byte {
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
	tw.Write([]byte(body))
	tw.Close()
	gz.Close()
	return b.Bytes()
}

// llama.cpp wird nur mit passender Prüfsumme ausgepackt.
func TestLlamaPruefsumme(t *testing.T) {
	pack := tgz("llama/"+exeName("llama-server"), "programm")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(pack) }))
	defer srv.Close()
	good := fmt.Sprintf("sha256:%x", sha256.Sum256(pack))
	for _, c := range []struct {
		sum string
		ok  bool
	}{{good, true}, {"sha256:" + strings.Repeat("0", 64), false}, {"", false}, {"sha256:abc", false}} {
		dir := t.TempDir()
		r := &Runtime{dir: dir}
		err := r.install("b1", srv.URL, "llama-b1.tar.gz", c.sum, nil)
		if (err == nil) != c.ok || (findServerBin(dir) != "") != c.ok {
			t.Errorf("Prüfsumme %q: %v", c.sum, err)
		}
	}
}

func TestOpenCodePruefsumme(t *testing.T) {
	pack := tgz("package/bin/"+exeName("opencode"), "agent")
	h := sha512.Sum512(pack)
	sum := "sha512-" + base64.StdEncoding.EncodeToString(h[:])
	tarball := ""
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".tgz") {
			w.Write(pack)
			return
		}
		tb := srv.URL + "/x.tgz"
		if tarball != "" {
			tb = tarball
		}
		fmt.Fprintf(w, `{"dist":{"tarball":%q,"integrity":%q}}`, tb, sum)
	}))
	defer srv.Close()
	try := func() bool {
		dir := t.TempDir()
		err := installNPM(srv.Client(), srv.URL, "@x/cli-linux-x64", "1.0.0", dir)
		b, _ := os.ReadFile(filepath.Join(dir, exeName("opencode")))
		if (err == nil) != (string(b) == "agent") {
			t.Fatalf("halb installiert: %v", err)
		}
		return err == nil
	}
	if !try() {
		t.Error("richtiges Paket abgelehnt")
	}
	tarball = "https://boese.example/x.tgz"
	if try() {
		t.Error("fremde Paketadresse angenommen")
	}
	tarball, sum = "", "sha512-"+base64.StdEncoding.EncodeToString(make([]byte, 64))
	if try() {
		t.Error("falsche Prüfsumme angenommen")
	}
	if sum = ""; try() {
		t.Error("fehlende Prüfsumme angenommen")
	}
}

// Von https geht es nie auf http zurück.
func TestKeineUnverschluesselteWeiterleitung(t *testing.T) {
	hit := false
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hit = true }))
	defer plain.Close()
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, plain.URL, 302) }))
	defer tls.Close()
	cl := tls.Client()
	cl.CheckRedirect = nurHTTPS
	if _, err := cl.Get(tls.URL); err == nil || hit {
		t.Error("Weiterleitung auf http wurde befolgt")
	}
	from, _ := http.NewRequest("GET", "https://a.example/", nil)
	to, _ := http.NewRequest("GET", "http://b.example/x", nil)
	if err := nurHTTPS(to, []*http.Request{from}); err != nil || to.URL.Scheme != "https" {
		t.Error("http-Spiegel wird nicht auf https umgestellt", err, to.URL)
	}
}

func TestPeerURL(t *testing.T) {
	udp := func(s string) net.Addr { a, _ := net.ResolveUDPAddr("udp", s); return a }
	for _, c := range []struct{ url, from, want string }{
		{"http://192.168.1.5:7778/", "192.168.1.5:7779", "http://192.168.1.5:7778/"},
		{"http://boese.example:80/", "192.168.1.9:7779", "http://192.168.1.9:80/"}, // zählt nur der Absender
		{"http://192.168.1.5:7778/", "93.184.216.34:7779", ""},
		{"https://192.168.1.5:7778/", "192.168.1.5:7779", ""},
		{"http://192.168.1.5/", "192.168.1.5:7779", ""},
		{"kaputt", "192.168.1.5:7779", ""},
	} {
		if got := peerURL(c.url, udp(c.from)); got != c.want {
			t.Errorf("%s von %s: %q, erwartet %q", c.url, c.from, got, c.want)
		}
	}
}
