package ytdlp

import (
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// lancerGroupe execute cmd sans fenetre console, dans un "job" Windows : fermer
// ou terminer le job arrete tous les descendants, y compris si Merlinus
// s'interrompt brutalement.
func lancerGroupe(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(job)
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		return err
	}
	// Terminer le job, puis le processus lui-meme s'il n'y etait pas encore.
	cmd.Cancel = func() error {
		_ = windows.TerminateJobObject(job, 1)
		return cmd.Process.Kill()
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	if err := rattacher(job, uint32(cmd.Process.Pid)); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	return cmd.Wait()
}

func rattacher(job windows.Handle, pid uint32) error {
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	err = windows.AssignProcessToJobObject(job, h)
	if err == windows.ERROR_ACCESS_DENIED {
		// Programme deja termine (ex. --version) : plus rien a rattacher.
		var code uint32
		q, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
		if e == nil {
			defer windows.CloseHandle(q)
			if windows.GetExitCodeProcess(q, &code) == nil && code != 259 { // STILL_ACTIVE
				return nil
			}
		}
	}
	return err
}
