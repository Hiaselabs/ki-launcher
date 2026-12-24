package main

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// Regeln für alles, was die KI-Zentrale aus dem Internet holt: nur verschlüsselt, und Programme erst nach
// bestandener Prüfsumme auspacken.

// nurHTTPS folgt Weiterleitungen, aber nie von https zurück auf unverschlüsseltes http.
func nurHTTPS(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("zu viele Weiterleitungen")
	}
	if via[0].URL.Scheme != "https" || req.URL.Scheme == "https" {
		return nil
	}
	if req.URL.Scheme == "http" && req.URL.Port() == "" { // dieselbe Adresse verschlüsselt versuchen
		req.URL.Scheme = "https"
		return nil
	}
	return errors.New("Weiterleitung auf eine unverschlüsselte Adresse abgelehnt")
}

func webClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, CheckRedirect: nurHTTPS}
}

// pruefeSHA256 vergleicht eine Datei mit einer Angabe wie „sha256:ab12…“ (so liefert GitHub sie zu jeder Datei).
func pruefeSHA256(file, want string) error {
	want = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(want), "sha256:"))
	if b, err := hex.DecodeString(want); err != nil || len(b) != sha256.Size {
		return errors.New("zu der Datei fehlt eine Prüfsumme, sie wird nicht installiert")
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != want {
		return errors.New("die Prüfsumme stimmt nicht, die Datei wurde beschädigt oder verändert")
	}
	return nil
}

// pruefeNPM vergleicht eine Datei mit der Angabe der npm-Registry („sha512-<Base64>“).
func pruefeNPM(file, integrity string) error {
	var want []byte
	for _, s := range strings.Fields(integrity) {
		if v, ok := strings.CutPrefix(s, "sha512-"); ok {
			want, _ = base64.StdEncoding.DecodeString(v)
		}
	}
	if len(want) != sha512.Size {
		return errors.New("zu dem Paket fehlt eine Prüfsumme, es wird nicht installiert")
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha512.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if string(h.Sum(nil)) != string(want) {
		return errors.New("die Prüfsumme stimmt nicht, das Paket wurde beschädigt oder verändert")
	}
	return nil
}

var sha256Re = regexp.MustCompile(`(?i)\b[0-9a-f]{64}\b`)

// fremdeSHA256 holt die Prüfsumme, die ein Server als <Adresse>.sha256 anbietet, sonst "".
func fremdeSHA256(u string) string {
	resp, err := webClient(15 * time.Second).Get(u + ".sha256")
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return ""
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return sha256Re.FindString(string(b))
}

// peerURL baut die Adresse eines gefundenen PCs aus dem echten Absender der Antwort. Die Antwort selbst kann
// jeder im WLAN schicken, deshalb zählt daraus nur der Port. So führt „Verbinden“ nie aus dem Heimnetz heraus.
func peerURL(claimed string, from net.Addr) string {
	u, err := url.Parse(claimed)
	if err != nil || u.Scheme != "http" || u.Port() == "" || !privateAddr(from.String()) {
		return ""
	}
	host, _, err := net.SplitHostPort(from.String())
	if err != nil {
		return ""
	}
	return fmt.Sprintf("http://%s/", net.JoinHostPort(host, u.Port()))
}
