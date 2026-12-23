//go:build android

package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

// Auf Android startet die App das Backend aus ihrem Bibliotheksordner. Hier fehlen
// /etc/resolv.conf und die üblichen Zertifikatsordner, deshalb richtet platformInit beides ein.

var certFile string

func platformInit(dataDir string) {
	servers := []string{}
	for _, s := range strings.FieldsFunc(os.Getenv("KIZ_DNS"), func(r rune) bool { return r == ',' || r == ' ' }) {
		if ip := net.ParseIP(strings.Trim(s, "[]")); ip != nil {
			servers = append(servers, net.JoinHostPort(ip.String(), "53"))
		}
	}
	servers = append(servers, "1.1.1.1:53", "8.8.8.8:53", "9.9.9.9:53")
	var n atomic.Uint32
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		d := net.Dialer{Timeout: 3 * time.Second}
		i := int(n.Add(1)-1) % len(servers)
		return d.DialContext(ctx, network, servers[i])
	}}

	// Zertifikate des Systems zu einer Datei bündeln, die llama.cpp (BoringSSL) lesen kann
	pemRe := regexp.MustCompile(`(?s)-----BEGIN CERTIFICATE-----.+?-----END CERTIFICATE-----`)
	var out []byte
	for _, dir := range []string{"/apex/com.android.conscrypt/cacerts", "/system/etc/security/cacerts"} {
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			b, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				continue
			}
			for _, m := range pemRe.FindAll(b, -1) {
				out = append(out, m...)
				out = append(out, '\n')
			}
		}
		if len(out) > 0 {
			break
		}
	}
	if len(out) > 0 {
		p := filepath.Join(dataDir, "cacert.pem")
		if os.WriteFile(p, out, 0o644) == nil {
			certFile = p
		}
	}
}

// Speicherbandbreite gängiger Handy-Chips in GB/s (Bus × Takt)
var socBW = []struct {
	re *regexp.Regexp
	bw float64
}{
	{regexp.MustCompile(`(?i)8 ?elite|SM8750|SM8850`), 85.3},
	{regexp.MustCompile(`(?i)8 ?gen ?3|SM8650`), 76.8},
	{regexp.MustCompile(`(?i)8s ?gen ?[34]|SM8635|SM8735`), 67.0},
	{regexp.MustCompile(`(?i)8 ?gen ?2|SM8550`), 67.0},
	{regexp.MustCompile(`(?i)dimensity ?9[34]00|MT699[13]`), 76.8},
	{regexp.MustCompile(`(?i)tensor ?g[45]`), 68.0},
	{regexp.MustCompile(`(?i)exynos ?2[45]00`), 76.8},
}

func platformHW(hw *HW) {
	hw.Detected = "Android"
	hw.OS = "android"
	soc := strings.TrimSpace(os.Getenv("KIZ_SOC"))
	dev := strings.TrimSpace(os.Getenv("KIZ_DEVICE"))
	name := soc
	if s := socName(soc); s != "" {
		name = s
	}
	if dev != "" {
		if name != "" {
			name += ", " + dev
		} else {
			name = dev
		}
	}
	if name != "" {
		hw.CPU.Name = name
	}
	hw.CPU.Cores = hw.CPU.Threads
	hw.CPU.Fast = fastCores(cpuMaxFreqs())
	hw.RAM.SwapGB = swapTotal()
	hw.RAM.Type = "LPDDR5X"
	hw.RAM.BwGBs = 51.2
	for _, s := range socBW {
		if s.re.MatchString(soc) || s.re.MatchString(name) {
			hw.RAM.BwGBs = s.bw
			break
		}
	}
	hw.GPUs = nil
}

// cpuMaxFreqs liest den Höchsttakt jedes Kerns.
func cpuMaxFreqs() []float64 {
	var out []float64
	files, _ := filepath.Glob("/sys/devices/system/cpu/cpu[0-9]*/cpufreq/cpuinfo_max_freq")
	for _, f := range files {
		if b, err := os.ReadFile(f); err == nil {
			if v := atof(string(b)); v > 0 {
				out = append(out, v)
			}
		}
	}
	return out
}

func swapTotal() float64 {
	b, _ := os.ReadFile("/proc/meminfo")
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) > 1 && f[0] == "SwapTotal:" {
			return atof(f[1]) / (1 << 20)
		}
	}
	return 0
}

func socName(model string) string {
	m := map[string]string{"SM8650": "Snapdragon 8 Gen 3", "SM8750": "Snapdragon 8 Elite", "SM8550": "Snapdragon 8 Gen 2", "SM8635": "Snapdragon 8s Gen 3", "SM8735": "Snapdragon 8s Gen 4", "SM7675": "Snapdragon 7+ Gen 3"}
	for k, v := range m {
		if strings.Contains(strings.ToUpper(model), k) {
			return v
		}
	}
	return ""
}
