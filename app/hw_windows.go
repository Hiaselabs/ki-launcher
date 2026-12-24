//go:build windows

package main

import (
	"encoding/json"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32      = syscall.NewLazyDLL("kernel32.dll")
	procMemStatus = kernel32.NewProc("GlobalMemoryStatusEx")
	procDiskFree  = kernel32.NewProc("GetDiskFreeSpaceExW")
)

type memStatusEx struct {
	Length, MemoryLoad                                 uint32
	TotalPhys, AvailPhys, TotalPageFile, AvailPageFile uint64
	TotalVirtual, AvailVirtual, AvailExtendedVirtual   uint64
}

func memNow() (total, free float64) {
	var m memStatusEx
	m.Length = uint32(unsafe.Sizeof(m))
	if r, _, _ := procMemStatus.Call(uintptr(unsafe.Pointer(&m))); r == 0 {
		return 0, 0
	}
	return float64(m.TotalPhys) / (1 << 30), float64(m.AvailPhys) / (1 << 30)
}

func diskFree(path string) float64 {
	p, _ := syscall.UTF16PtrFromString(path)
	var free uint64
	if r, _, _ := procDiskFree.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&free)), 0, 0); r == 0 {
		return 0
	}
	return float64(free) / 1e9
}

func diskTotal(path string) float64 {
	p, _ := syscall.UTF16PtrFromString(path)
	var free, total uint64
	if r, _, _ := procDiskFree.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&free)), uintptr(unsafe.Pointer(&total)), 0); r == 0 {
		return 0
	}
	return float64(total) / 1e9
}

const psScript = `$ErrorActionPreference='SilentlyContinue'
$c=Get-CimInstance Win32_Processor|Select-Object -First 1 Name,NumberOfCores,NumberOfLogicalProcessors
$m=@(Get-CimInstance Win32_PhysicalMemory|Select-Object Capacity,ConfiguredClockSpeed,Speed,SMBIOSMemoryType)
$g=@(Get-CimInstance Win32_VideoController|Select-Object Name,AdapterRAM)
$r=@(Get-ItemProperty 'HKLM:\SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}\0*'|ForEach-Object{[pscustomobject]@{Name=$_.DriverDesc;Mem=$_.'HardwareInformation.qwMemorySize'}})
[pscustomobject]@{cpu=$c;mem=$m;gpu=$g;reg=$r}|ConvertTo-Json -Depth 4 -Compress`

type psOut struct {
	CPU struct {
		Name    string `json:"Name"`
		Cores   int    `json:"NumberOfCores"`
		Threads int    `json:"NumberOfLogicalProcessors"`
	} `json:"cpu"`
	Mem []struct {
		Capacity   float64 `json:"Capacity"`
		Configured int     `json:"ConfiguredClockSpeed"`
		Speed      int     `json:"Speed"`
		Type       int     `json:"SMBIOSMemoryType"`
	} `json:"mem"`
	GPU []struct {
		Name       string  `json:"Name"`
		AdapterRAM float64 `json:"AdapterRAM"`
	} `json:"gpu"`
	Reg []struct {
		Name string `json:"Name"`
		Mem  any    `json:"Mem"`
	} `json:"reg"`
}

var smbiosType = map[int]string{24: "DDR3", 26: "DDR4", 29: "LPDDR3", 30: "LPDDR4", 34: "DDR5", 35: "LPDDR5"}

func detectHW() HW {
	var hw HW
	hw.Detected = "Windows"
	hw.RAM.TotalGB, hw.RAM.FreeGB = memNow()
	c := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", psScript)
	hideProc(c)
	b, err := c.Output()
	var o psOut
	if err == nil {
		s := strings.TrimSpace(string(b))
		if i := strings.Index(s, "{"); i >= 0 {
			s = s[i:]
		}
		json.Unmarshal([]byte(s), &o)
	}
	hw.CPU = CPU{Name: strings.TrimSpace(o.CPU.Name), Cores: o.CPU.Cores, Threads: o.CPU.Threads}
	if hw.CPU.Cores == 0 {
		hw.CPU.Cores = 4
	}
	for _, m := range o.Mem {
		hw.RAM.Modules++
		sp := m.Configured
		if sp == 0 {
			sp = m.Speed
		}
		if sp > hw.RAM.MTS {
			hw.RAM.MTS = sp
		}
		if t, ok := smbiosType[m.Type]; ok {
			hw.RAM.Type = t
		}
	}
	if hw.RAM.Type == "" && hw.RAM.MTS >= 4400 {
		hw.RAM.Type = "DDR5"
	}
	regMem := map[string]float64{}
	for _, r := range o.Reg {
		switch v := r.Mem.(type) {
		case float64:
			regMem[r.Name] = v
		}
	}
	var gpus []GPU
	for _, g := range o.GPU {
		gb := g.AdapterRAM / (1 << 30)
		if v, ok := regMem[g.Name]; ok && v > 0 {
			gb = v / (1 << 30)
		}
		gpus = append(gpus, GPU{Name: g.Name, VramGB: gb})
	}
	hw.GPUs = cleanGPUs(gpus)
	return hw
}

type procMemCounters struct {
	CB, PageFaultCount                                                                       uint32
	PeakWorkingSet, WorkingSet, QuotaPeakPaged, QuotaPaged, QuotaPeakNonPaged, QuotaNonPaged uintptr
	Pagefile, PeakPagefile, Private                                                          uintptr
}

var procProcMem = kernel32.NewProc("K32GetProcessMemoryInfo")

// procMem liest den RAM eines Prozesses: gesamt und ohne eingeblendete Dateien.
func procMem(pid int) (rss, anon int64) {
	h, err := syscall.OpenProcess(0x1000, false, uint32(pid)) // PROCESS_QUERY_LIMITED_INFORMATION
	if err != nil {
		return 0, 0
	}
	defer syscall.CloseHandle(h)
	var m procMemCounters
	m.CB = uint32(unsafe.Sizeof(m))
	if r, _, _ := procProcMem.Call(uintptr(h), uintptr(unsafe.Pointer(&m)), uintptr(m.CB)); r == 0 {
		return 0, 0
	}
	return int64(m.WorkingSet), min(int64(m.Private), int64(m.WorkingSet))
}
