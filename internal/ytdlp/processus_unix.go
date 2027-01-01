//go:build !windows

package ytdlp

import (
	"os/exec"
	"syscall"
)

// lancerGroupe execute cmd dans son propre groupe de processus : l'annulation
// arrete tout le groupe, donc aussi les descendants.
func lancerGroupe(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	return cmd.Run()
}
