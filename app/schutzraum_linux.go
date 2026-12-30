package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	schutzLesen = true
	schutzNetz  = true
)

func schutzHilfe(aus string) error {
	if strings.Contains(aus, "uid map") || strings.Contains(aus, "namespace") || strings.Contains(aus, "RTM_NEWADDR") {
		return errors.New("Dein Linux erlaubt bubblewrap keine eigenen Namensräume (" + kurz(aus) + "). Unter Ubuntu ab 24.04 fehlt dafür ein AppArmor-Profil für /usr/bin/bwrap.")
	}
	return errors.New("bubblewrap startet nicht: " + kurz(aus))
}

func kurz(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 200 {
		s = strings.ToValidUTF8(s[:200], "") + "…"
	}
	return s
}

func schutzStart(root, command string, netz bool, env []string) (*schutzLauf, error) {
	bw, err := exec.LookPath("bwrap")
	if err != nil {
		return nil, errors.New("Dafür fehlt das Paket „bubblewrap“. Installieren zum Beispiel mit: sudo apt install bubblewrap")
	}
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	home, _ := os.UserHomeDir()
	c := exec.Command(bw, bwrapArgs(root, home, os.Getenv("PATH"), netz)...)
	c.Args = append(c.Args, shellCmd(command).Args...)
	c.Dir = root
	c.Env = schutzUmgebung(env, "/tmp")
	return &schutzLauf{cmd: c}, nil // --die-with-parent und der eigene PID-Raum beenden auch Hintergrundprozesse
}

// imOrdner sagt, ob p gleich dir ist oder darin liegt.
func imOrdner(dir, p string) bool {
	r, err := filepath.Rel(dir, p)
	return err == nil && r != ".." && !strings.HasPrefix(r, "../")
}

func bwrapArgs(root, home, pfad string, netz bool) []string {
	a := []string{"--die-with-parent", "--new-session", "--unshare-all", "--cap-drop", "ALL"}
	if netz {
		a = append(a, "--share-net")
	}
	ro := func(p string) { a = append(a, "--ro-bind-try", p, p) }
	ro("/usr")
	for _, d := range []string{"/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32"} {
		if t, err := os.Readlink(d); err == nil {
			a = append(a, "--symlink", t, d)
		} else {
			ro(d)
		}
	}
	for _, d := range []string{"/etc", "/opt", "/nix", "/snap", "/home/linuxbrew/.linuxbrew", "/var/lib/snapd/snap"} {
		ro(d)
	}
	a = append(a, "--proc", "/proc", "--dev", "/dev", "--tmpfs", "/tmp", "--tmpfs", "/run")
	if netz { // /etc/resolv.conf zeigt oft nach /run
		if p, err := filepath.EvalSymlinks("/etc/resolv.conf"); err == nil && strings.HasPrefix(p, "/run/") {
			ro(filepath.Dir(p))
		}
	}
	if home != "" && home != "/" {
		a = append(a, "--tmpfs", home)
		for _, d := range lesbareOrdner(home, pfad) {
			ro(d)
		}
	}
	a = append(a, "--bind", root, root)
	// Was hier steht, führt Git später außerhalb des Schutzraums aus
	ro(filepath.Join(root, ".git", "hooks"))
	ro(filepath.Join(root, ".git", "config"))
	// Alles Übrige ist leer und nur lesbar. Sonst sähe Schreiben daneben erfolgreich aus und wäre danach verschwunden.
	a = append(a, "--remount-ro", "/")
	if home != "" && home != "/" && !imOrdner(root, home) {
		a = append(a, "--remount-ro", home)
	}
	return append(a, "--chdir", root, "--")
}
