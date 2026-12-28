package proc

import (
	"errors"
	"os/exec"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var resumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

// run runs cmd in its own hidden console, in a job object that takes all its
// descendants with it: on cancel, once the program exits, and should the server
// die.
func run(cmd *exec.Cmd) error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(job) }() // kills what is left

	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return err
	}

	// Suspended, so that it cannot start anything before it is in the job.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW}
	// ssh would wait for an answer on the hidden console. Sent to an askpass
	// program that does not exist, it fails instead.
	cmd.Env = append(cmd.Environ(), "SSH_ASKPASS_REQUIRE=force", "SSH_ASKPASS=false")
	cmd.Cancel = func() error {
		return errors.Join(windows.TerminateJobObject(job, 1), cmd.Process.Kill())
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	var assigned error
	err = cmd.Process.WithHandle(func(process uintptr) {
		if assigned = windows.AssignProcessToJobObject(job, windows.Handle(process)); assigned != nil {
			return
		}
		if status, _, _ := resumeProcess.Call(process); status != 0 {
			assigned = windows.NTStatus(status)
		}
	})
	if err := errors.Join(err, assigned); err != nil {
		_ = cmd.Process.Kill()
		return errors.Join(err, cmd.Wait())
	}
	return cmd.Wait()
}
