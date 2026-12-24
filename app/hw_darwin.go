//go:build darwin

package main

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

func sysctl(name string) string {
	b, _ := exec.Command("sysctl", "-n", name).Output()
	return strings.TrimSpace(string(b))
}

func memNow() (total, free float64) {
	total = atof(sysctl("hw.memsize")) / (1 << 30)
	page := atof(sysctl("hw.pagesize"))
	if page == 0 {
		page = 16384
	}
	b, _ := exec.Command("vm_stat").Output()
	var pages float64
	for _, l := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		v = strings.TrimSuffix(strings.TrimSpace(v), ".")
		n, _ := strconv.ParseFloat(v, 64)
		switch k {
		case "Pages free", "Pages inactive", "Pages speculative", "Pages purgeable":
			pages += n
		}
	}
	free = pages * page / (1 << 30)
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
	hw.Detected = "macOS"
	hw.RAM.TotalGB, hw.RAM.FreeGB = memNow()
	hw.CPU.Name = sysctl("machdep.cpu.brand_string")
	hw.CPU.Cores, _ = strconv.Atoi(sysctl("hw.physicalcpu"))
	hw.CPU.Threads, _ = strconv.Atoi(sysctl("hw.logicalcpu"))
	if strings.Contains(hw.CPU.Name, "Apple") {
		hw.RAM.Type = "unified"
		hw.GPUs = []GPU{{Name: hw.CPU.Name, Integrated: true}}
	}
	return hw
}

// procMem liest den RAM eines Prozesses. Den Anteil eingeblendeter Dateien nennt macOS hier nicht.
func procMem(pid int) (rss, anon int64) {
	b, _ := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	rss = int64(atof(strings.TrimSpace(string(b)))) << 10
	return rss, 0
}
