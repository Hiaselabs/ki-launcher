package main

import (
	"bufio"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

type CPU struct {
	Name    string `json:"name"`
	Cores   int    `json:"cores"`
	Threads int    `json:"threads"`
	Fast    int    `json:"fast,omitempty"` // schnelle Kerne (Handy: ohne die Stromsparkerne)
}
type RAM struct {
	TotalGB float64 `json:"totalGB"`
	FreeGB  float64 `json:"freeGB"`
	Type    string  `json:"type,omitempty"`
	MTS     int     `json:"mts,omitempty"`
	Modules int     `json:"modules,omitempty"`
	BwGBs   float64 `json:"bwGBs,omitempty"`
	SwapGB  float64 `json:"swapGB,omitempty"`
}
type GPU struct {
	Name       string   `json:"name"`
	VramGB     float64  `json:"vramGB,omitempty"`
	VramFreeGB *float64 `json:"vramFreeGB,omitempty"`
	Integrated bool     `json:"integrated,omitempty"`
}
type Device struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	TotalGB float64 `json:"totalGB"`
	FreeGB  float64 `json:"freeGB"`
}
type HW struct {
	OS         string   `json:"os"`
	Arch       string   `json:"arch"`
	CPU        CPU      `json:"cpu"`
	RAM        RAM      `json:"ram"`
	GPUs       []GPU    `json:"gpus"`
	DiskFreeGB float64  `json:"diskFreeGB"`
	DiskTotGB  float64  `json:"diskTotalGB"`
	Devices    []Device `json:"devices,omitempty"`
	Detected   string   `json:"detected"`
}

type HWCache struct {
	a       *App
	mu      sync.Mutex
	full    *HW
	at      time.Time
	devAt   time.Time
	running bool
}

func NewHWCache(a *App) *HWCache { return &HWCache{a: a} }

// Get liefert die Hardware. Die vollständige Erkennung läuft einmal (oder auf Wunsch),
// freier RAM und Grafikspeicher werden bei jedem Aufruf frisch gemessen.
func (h *HWCache) Get(refresh bool) HW {
	h.mu.Lock()
	if h.full == nil || refresh {
		h.mu.Unlock()
		full := detectHW()
		full.OS, full.Arch = runtime.GOOS, runtime.GOARCH
		h.mu.Lock()
		h.full = &full
		h.at = time.Now()
	}
	out := *h.full
	out.GPUs = append([]GPU{}, h.full.GPUs...)
	h.mu.Unlock()

	total, free := memNow()
	if total > 0 {
		out.RAM.TotalGB, out.RAM.FreeGB = total, free
	}
	out.DiskFreeGB = diskFree(h.a.dataDir)
	out.DiskTotGB = diskTotal(h.a.dataDir)
	nvidiaFree(&out)
	h.applyDevices(&out, refresh)
	return out
}

var devRe = regexp.MustCompile(`^\s*([A-Za-z]+\d+):\s*(.+?)\s*\((\d+)\s*MiB,\s*(\d+)\s*MiB free\)`)

// applyDevices fragt llama.cpp nach den Geräten. Das funktioniert für jeden Hersteller
// (Vulkan, Metal, CUDA) und liefert auch den freien Grafikspeicher.
func (h *HWCache) applyDevices(out *HW, refresh bool) {
	bin := h.a.rt.Bin()
	if bin == "" || runtime.GOOS == "android" { // auf dem Handy rechnet nur der Prozessor
		return
	}
	h.mu.Lock()
	stale := refresh || time.Since(h.devAt) > 60*time.Second
	cached := h.full.Devices
	if stale {
		h.devAt = time.Now()
	}
	h.mu.Unlock()
	if stale {
		args := []string{"--list-devices"}
		if filepath.Base(bin) == "llama" || filepath.Base(bin) == "llama.exe" {
			args = []string{"serve", "--list-devices"}
		}
		c := exec.Command(bin, args...)
		c.Dir = filepath.Dir(bin)
		hideProc(c)
		done := make(chan []byte, 1)
		go func() { b, _ := c.CombinedOutput(); done <- b }()
		var b []byte
		select {
		case b = <-done:
		case <-time.After(15 * time.Second):
			if c.Process != nil {
				c.Process.Kill()
			}
		}
		var devs []Device
		sc := bufio.NewScanner(strings.NewReader(string(b)))
		for sc.Scan() {
			if m := devRe.FindStringSubmatch(sc.Text()); m != nil {
				devs = append(devs, Device{ID: m[1], Name: m[2], TotalGB: atof(m[3]) / 1024, FreeGB: atof(m[4]) / 1024})
			}
		}
		h.mu.Lock()
		h.full.Devices = devs
		cached = devs
		h.mu.Unlock()
	}
	out.Devices = cached
	// Freien Grafikspeicher übernehmen, wenn llama.cpp die Karte meldet
	for i := range out.GPUs {
		g := &out.GPUs[i]
		if g.Integrated {
			continue
		}
		for _, d := range cached {
			if nameMatch(g.Name, d.Name) && d.TotalGB > 1 {
				f := d.FreeGB
				g.VramFreeGB = &f
				if g.VramGB < d.TotalGB-0.5 {
					g.VramGB = d.TotalGB
				}
			}
		}
	}
}

func nameMatch(a, b string) bool {
	norm := func(s string) string {
		s = strings.ToLower(s)
		for _, x := range []string{"(r)", "(tm)", "nvidia", "amd", "intel", "geforce", "radeon", "graphics", "laptop gpu", "series"} {
			s = strings.ReplaceAll(s, x, "")
		}
		return strings.Join(strings.Fields(s), " ")
	}
	na, nb := norm(a), norm(b)
	return na != "" && nb != "" && (strings.Contains(na, nb) || strings.Contains(nb, na))
}

var integratedRe = regexp.MustCompile(`(?i)iris|uhd|hd graphics|radeon\(tm\) graphics|radeon graphics|vega \d\b|\d{3}m\b|8060s|8050s|apple|adreno|mali`)
var discreteIntelRe = regexp.MustCompile(`(?i)arc.*\b[ab]\d{3}\b`)

func isIntegrated(name string) bool {
	if discreteIntelRe.MatchString(name) {
		return false
	}
	if strings.Contains(strings.ToLower(name), "intel") && !discreteIntelRe.MatchString(name) {
		return true
	}
	return integratedRe.MatchString(name)
}

var skipGPURe = regexp.MustCompile(`(?i)basic display|basic render|remote|virtual|parsec|mirage|citrix|vmware|hyper-v|spacedesk|displaylink|meta virtual`)

// nvidiaFree ergänzt Gesamt- und freien Grafikspeicher bei NVIDIA-Karten.
func nvidiaFree(out *HW) {
	has := false
	for _, g := range out.GPUs {
		if strings.Contains(strings.ToLower(g.Name), "nvidia") || strings.Contains(strings.ToLower(g.Name), "geforce") || strings.Contains(strings.ToLower(g.Name), "rtx") {
			has = true
		}
	}
	if !has {
		return
	}
	p, err := exec.LookPath("nvidia-smi")
	if err != nil {
		return
	}
	c := exec.Command(p, "--query-gpu=name,memory.total,memory.free", "--format=csv,noheader,nounits")
	hideProc(c)
	b, err := c.Output()
	if err != nil {
		return
	}
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		f := strings.Split(line, ",")
		if len(f) < 3 {
			continue
		}
		name := strings.TrimSpace(f[0])
		tot, free := atof(f[1])/1024, atof(f[2])/1024
		for i := range out.GPUs {
			if nameMatch(out.GPUs[i].Name, name) {
				out.GPUs[i].VramGB = tot
				out.GPUs[i].VramFreeGB = &free
			}
		}
	}
}

func cleanGPUs(in []GPU) []GPU {
	var out []GPU
	seen := map[string]bool{}
	for _, g := range in {
		g.Name = strings.TrimSpace(g.Name)
		if g.Name == "" || skipGPURe.MatchString(g.Name) || seen[g.Name] {
			continue
		}
		seen[g.Name] = true
		g.Integrated = g.Integrated || isIntegrated(g.Name)
		if g.Integrated {
			g.VramGB = 0
			g.VramFreeGB = nil
		}
		out = append(out, g)
	}
	return out
}
