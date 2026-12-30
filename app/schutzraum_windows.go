package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

const (
	schutzLesen = false
	schutzNetz  = false
)

var (
	adv32                    = syscall.NewLazyDLL("advapi32.dll")
	ntdll                    = syscall.NewLazyDLL("ntdll.dll")
	procCreateRestrictedTok  = adv32.NewProc("CreateRestrictedToken")
	procSetTokenInformation  = adv32.NewProc("SetTokenInformation")
	procGetNamedSecurityInfo = adv32.NewProc("GetNamedSecurityInfoW")
	procSDToString           = adv32.NewProc("ConvertSecurityDescriptorToStringSecurityDescriptorW")
	procTerminateJobObject   = k32.NewProc("TerminateJobObject")
	procNtResumeProcess      = ntdll.NewProc("NtResumeProcess")

	niedrigMu sync.Mutex
	niedrigOK = map[string]bool{}
)

func schutzHilfe(aus string) error {
	return errors.New("Windows lässt den Schutzraum nicht starten: " + strings.Join(strings.Fields(aus), " "))
}

// niedrigToken liefert das eigene Anmelde-Token, aber mit niedriger Integritätsstufe und ohne Sonderrechte.
// Windows verweigert damit jedes Schreiben in Ordner, die nicht ausdrücklich dafür freigegeben sind.
func niedrigToken() (syscall.Token, error) {
	self, err := syscall.GetCurrentProcess()
	if err != nil {
		return 0, err
	}
	var alt, neu syscall.Token
	if err := syscall.OpenProcessToken(self, syscall.TOKEN_DUPLICATE|syscall.TOKEN_QUERY|syscall.TOKEN_ASSIGN_PRIMARY|syscall.TOKEN_ADJUST_DEFAULT, &alt); err != nil {
		return 0, err
	}
	defer alt.Close()
	// 1 = DISABLE_MAX_PRIVILEGE, 4 = LUA_TOKEN
	if r, _, e := procCreateRestrictedTok.Call(uintptr(alt), 1|4, 0, 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&neu))); r == 0 {
		return 0, fmt.Errorf("CreateRestrictedToken: %v", e)
	}
	sid, err := syscall.StringToSid("S-1-16-4096") // Low Mandatory Level
	if err != nil {
		neu.Close()
		return 0, err
	}
	stufe := struct {
		Sid  *syscall.SID
		Attr uint32
	}{sid, 0x20} // SE_GROUP_INTEGRITY
	if r, _, e := procSetTokenInformation.Call(uintptr(neu), 25, uintptr(unsafe.Pointer(&stufe)), unsafe.Sizeof(stufe)+uintptr(sid.Len())); r == 0 {
		neu.Close()
		return 0, fmt.Errorf("SetTokenInformation: %v", e)
	}
	return neu, nil
}

// istNiedrig prüft, ob ein Ordner schon für die niedrige Stufe freigegeben ist.
func istNiedrig(dir string) bool {
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return false
	}
	var sd uintptr
	if r, _, _ := procGetNamedSecurityInfo.Call(uintptr(unsafe.Pointer(p)), 1, 0x10, 0, 0, 0, 0, uintptr(unsafe.Pointer(&sd))); r != 0 || sd == 0 {
		return false
	}
	defer syscall.LocalFree(syscall.Handle(sd))
	var s *uint16
	if r, _, _ := procSDToString.Call(sd, 1, 0x10, uintptr(unsafe.Pointer(&s)), 0); r == 0 || s == nil {
		return false
	}
	defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(s)))
	t := syscall.UTF16ToString(unsafe.Slice(s, 1024)[:utf16Len(s)])
	return strings.Contains(t, ";;;LW)")
}

func utf16Len(p *uint16) int {
	n := 0
	for *(*uint16)(unsafe.Add(unsafe.Pointer(p), 2*n)) != 0 {
		n++
	}
	return n
}

// freigeben erlaubt der niedrigen Stufe das Schreiben in einem Ordner. Für alles andere ändert sich dort nichts.
func freigeben(dir string) error {
	niedrigMu.Lock()
	defer niedrigMu.Unlock()
	if niedrigOK[dir] {
		return nil
	}
	if !istNiedrig(dir) {
		ic := filepath.Join(os.Getenv("SystemRoot"), "System32", "icacls.exe")
		c := exec.Command(ic, dir, "/setintegritylevel", "(OI)(CI)L", "/T", "/C", "/Q")
		hideProc(c)
		out, err := c.CombinedOutput()
		if !istNiedrig(dir) {
			return fmt.Errorf("Der Ordner %s lässt sich nicht freigeben (%v %s).", dir, err, strings.TrimSpace(decodeOutput(out)))
		}
	}
	niedrigOK[dir] = true
	return nil
}

// sperren stellt einen Ordner oder eine Datei im freigegebenen Projekt wieder auf die normale Stufe.
func sperren(p string) error {
	niedrigMu.Lock()
	defer niedrigMu.Unlock()
	if !istNiedrig(p) && niedrigOK["zu:"+p] {
		return nil
	}
	stufe := "M"
	if fi, err := os.Stat(p); err == nil && fi.IsDir() {
		stufe = "(OI)(CI)M"
	}
	c := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "icacls.exe"), p, "/setintegritylevel", stufe, "/T", "/C", "/Q")
	hideProc(c)
	out, err := c.CombinedOutput()
	if istNiedrig(p) {
		return fmt.Errorf("%s lässt sich nicht schützen (%v %s).", p, err, strings.TrimSpace(decodeOutput(out)))
	}
	niedrigOK["zu:"+p] = true
	return nil
}

func schutzStart(root, command string, netz bool, env []string) (*schutzLauf, error) {
	tmp := filepath.Join(os.TempDir(), "kiz-schutzraum")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		return nil, err
	}
	for _, d := range []string{tmp, root} {
		if err := freigeben(d); err != nil {
			return nil, err
		}
	}
	for _, p := range gitGeschuetzt(root) {
		if err := sperren(p); err != nil {
			return nil, err
		}
	}
	tok, err := niedrigToken()
	if err != nil {
		return nil, schutzHilfe(err.Error())
	}
	c := shellCmd(command)
	c.Dir = root
	c.Env = schutzUmgebung(env, tmp)
	c.SysProcAttr.Token = tok
	c.SysProcAttr.CreationFlags |= 0x4 // CREATE_SUSPENDED: erst in das Job-Objekt, dann loslaufen
	job, _, e := procCreateJobObject.Call(0, 0)
	if job == 0 {
		tok.Close()
		return nil, schutzHilfe(e.Error())
	}
	var info jobExtLimit
	info.Basic.LimitFlags = 0x2000 // KILL_ON_JOB_CLOSE, ohne Ausbruch
	procSetInformationJobObject.Call(job, 9, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	return &schutzLauf{cmd: c, gestartet: func() error {
		h, err := syscall.OpenProcess(0x0001|0x0100|0x0800, false, uint32(c.Process.Pid)) // TERMINATE, SET_QUOTA, SUSPEND_RESUME
		if err != nil {
			return err
		}
		defer syscall.CloseHandle(h)
		if r, _, e := procAssignProcessToJobObject.Call(job, uintptr(h)); r == 0 {
			return fmt.Errorf("AssignProcessToJobObject: %v", e)
		}
		if r, _, _ := procNtResumeProcess.Call(uintptr(h)); r != 0 {
			return fmt.Errorf("NtResumeProcess: %x", r)
		}
		return nil
	}, aufraeumen: func() {
		procTerminateJobObject.Call(job, 1)
		syscall.CloseHandle(syscall.Handle(job))
		tok.Close()
	}}, nil
}
