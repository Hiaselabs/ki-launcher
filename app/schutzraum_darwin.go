package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const (
	schutzLesen = true
	schutzNetz  = true
)

func schutzHilfe(aus string) error {
	aus = strings.Join(strings.Fields(aus), " ")
	if len(aus) > 200 {
		aus = strings.ToValidUTF8(aus[:200], "") + "…"
	}
	return errors.New("sandbox-exec startet nicht: " + aus)
}

func schutzStart(root, command string, netz bool, env []string) (*schutzLauf, error) {
	const sb = "/usr/bin/sandbox-exec"
	if _, err := os.Stat(sb); err != nil {
		return nil, errors.New("Auf diesem Mac fehlt sandbox-exec.")
	}
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	tmp, err := os.MkdirTemp("", "kiz-schutzraum-")
	if err != nil {
		return nil, err
	}
	if r, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = r
	}
	home, _ := os.UserHomeDir()
	port := 0
	if appRef != nil {
		port = appRef.port
	}
	c := exec.Command(sb, append([]string{"-p", seatbelt(root, tmp, home, os.Getenv("PATH"), netz, port)}, shellCmd(command).Args...)...)
	c.Dir = root
	c.Env = schutzUmgebung(env, tmp)
	return &schutzLauf{cmd: c, aufraeumen: func() {
		if c.Process != nil {
			syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
		}
		os.RemoveAll(tmp)
	}}, nil
}

// seatbelt baut das Regelwerk. Es gilt die letzte passende Regel.
func seatbelt(root, tmp, home, pfad string, netz bool, port int) string {
	q := strconv.Quote
	var b strings.Builder
	b.WriteString(`(version 1)
(deny default)
(allow process-exec) (allow process-fork)
(allow signal (target same-sandbox)) (allow process-info* (target same-sandbox))
(allow sysctl-read) (allow file-map-executable)
(allow ipc-posix-sem) (allow ipc-posix-shm-read-data (ipc-posix-name "apple.shm.notification_center"))
(allow mach-lookup (global-name "com.apple.system.opendirectoryd.libinfo") (global-name "com.apple.system.opendirectoryd.membership")
  (global-name "com.apple.system.logger") (global-name "com.apple.system.notification_center") (global-name "com.apple.bsd.dirhelper"))
(allow pseudo-tty) (allow file-ioctl)
(allow file-read*)
`)
	if home != "" && home != "/" {
		b.WriteString("(deny file-read* (subpath " + q(home) + "))\n(allow file-read-metadata)\n")
		for _, d := range lesbareOrdner(home, pfad) {
			b.WriteString("(allow file-read* (subpath " + q(d) + "))\n")
		}
	}
	for _, d := range []string{root, tmp} {
		b.WriteString("(allow file-read* file-write* (subpath " + q(d) + "))\n")
	}
	b.WriteString(`(allow file-write* (literal "/dev/null") (literal "/dev/zero") (literal "/dev/tty") (literal "/dev/ptmx") (regex #"^/dev/ttys[0-9]+$") (regex #"^/dev/fd/"))` + "\n")
	b.WriteString("(deny file-write* (subpath " + q(filepath.Join(root, ".git", "hooks")) + ") (literal " + q(filepath.Join(root, ".git", "config")) + "))\n")
	if netz {
		b.WriteString(`(allow network-outbound) (allow network-inbound) (allow network-bind) (allow system-socket)
(allow mach-lookup (global-name "com.apple.SecurityServer") (global-name "com.apple.trustd.agent") (global-name "com.apple.networkd") (global-name "com.apple.ocspd")
  (global-name "com.apple.SystemConfiguration.configd") (global-name "com.apple.SystemConfiguration.DNSConfiguration") (global-name "com.apple.dnssd.service"))
(deny network-outbound (subpath "/var/run") (subpath "/private/var/run") (subpath "/private/tmp"))
(allow network-outbound (literal "/private/var/run/mDNSResponder"))
`)
		if port > 0 { // die eigene Oberfläche
			b.WriteString(`(deny network-outbound (remote ip "localhost:` + strconv.Itoa(port) + `"))` + "\n")
		}
	}
	return b.String()
}
