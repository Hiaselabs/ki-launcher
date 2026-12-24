//go:build linux

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
)

func memNow() (total, free float64) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0
	}
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "MemTotal:":
			total = atof(f[1]) / (1 << 20)
		case "MemAvailable:":
			free = atof(f[1]) / (1 << 20)
		}
	}
	return
}

func diskFree(path string) float64 {
	var s syscall.Statfs_t
	if syscall.Statfs(path, &s) != nil {
		return 0
	}
	return float64(s.Bavail) * float64(s.Bsize) / 1e9
}

func diskTotal(path string) float64 {
	var s syscall.Statfs_t
	if syscall.Statfs(path, &s) != nil {
		return 0
	}
	return float64(s.Blocks) * float64(s.Bsize) / 1e9
}

func detectHW() HW {
	var hw HW
	hw.Detected = "Linux"
	hw.RAM.TotalGB, hw.RAM.FreeGB = memNow()
	b, _ := os.ReadFile("/proc/cpuinfo")
	cores := map[string]bool{}
	var phys, core string
	for _, l := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "model name":
			if hw.CPU.Name == "" {
				hw.CPU.Name = v
			}
		case "physical id":
			phys = v
		case "core id":
			core = v
			cores[phys+"/"+core] = true
		}
	}
	hw.CPU.Threads = runtime.NumCPU()
	hw.CPU.Cores = len(cores)
	if hw.CPU.Cores == 0 {
		hw.CPU.Cores = max(1, hw.CPU.Threads/2)
	}
	var gpus []GPU
	if out, err := exec.Command("lspci", "-mm").Output(); err == nil {
		for _, l := range strings.Split(string(out), "\n") {
			if !(strings.Contains(l, "VGA") || strings.Contains(l, "3D controller") || strings.Contains(l, "Display controller")) {
				continue
			}
			parts := strings.Split(l, "\"")
			if len(parts) >= 6 {
				gpus = append(gpus, GPU{Name: strings.TrimSpace(parts[3] + " " + parts[5])})
			}
		}
	}
	// AMD-Grafikspeicher aus sysfs
	cards, _ := filepath.Glob("/sys/class/drm/card*/device/mem_info_vram_total")
	for _, c := range cards {
		tb, _ := os.ReadFile(c)
		ub, _ := os.ReadFile(strings.Replace(c, "vram_total", "vram_used", 1))
		tot := atof(string(tb)) / (1 << 30)
		used := atof(string(ub)) / (1 << 30)
		if tot < 1 {
			continue
		}
		for i := range gpus {
			n := strings.ToLower(gpus[i].Name)
			if (strings.Contains(n, "amd") || strings.Contains(n, "radeon") || strings.Contains(n, "ati")) && gpus[i].VramGB == 0 {
				f := tot - used
				gpus[i].VramGB, gpus[i].VramFreeGB = tot, &f
				break
			}
		}
	}
	hw.GPUs = cleanGPUs(gpus)
	platformHW(&hw)
	return hw
}

// procMem liest den RAM eines Prozesses: gesamt und ohne eingeblendete Dateien.
func procMem(pid int) (rss, anon int64) {
	b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	for _, l := range strings.Split(string(b), "\n") {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "VmRSS:":
			rss = int64(atof(f[1])) << 10
		case "RssAnon:":
			anon = int64(atof(f[1])) << 10
		}
	}
	return
}
