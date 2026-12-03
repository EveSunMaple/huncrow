package format

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

func localCommand(ctx context.Context, target commandTarget, args []string) (*exec.Cmd, error) {
	switch strings.ToLower(filepath.Ext(args[0])) {
	case ".cmd", ".bat":
		return batchCommand(ctx, target, args)
	default:
		cmd := exec.CommandContext(ctx, args[0], args[1:]...)
		cmd.Env = target.env
		return cmd, nil
	}
}

func batchCommand(ctx context.Context, target commandTarget, args []string) (*exec.Cmd, error) {
	systemDir, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	exe := filepath.Join(systemDir, "cmd.exe")
	cmd := exec.CommandContext(ctx, exe)
	cmd.Env = append(slices.Clip(target.env), "NoDefaultCurrentDirectoryInExePath=1")
	line := windows.EscapeArg(exe) + ` /d /s /v:off /c "`
	for i, arg := range args {
		// Keep each expanded value inside a pair of cmd.exe quotes. A normal
		// npm shim forwards the quoted arguments with %*, with no CALL pass.
		if strings.ContainsAny(arg, "\"\r\n\x00") {
			return nil, fmt.Errorf("formatter batch argument %d contains a quote, line break, or NUL", i)
		}
		if i > 0 {
			line += " "
			// Double trailing backslashes for a native executable receiving %*.
			arg += strings.Repeat(`\`, len(arg)-len(strings.TrimRight(arg, `\`)))
		}
		key := "_HUNCROW_FORMAT_ARG_" + strconv.Itoa(i)
		line += `"%` + key + `%"`
		cmd.Env = append(cmd.Env, key+"="+arg)
	}
	cmd.SysProcAttr = &windows.SysProcAttr{CmdLine: line + `"`}
	return cmd, nil
}

func runProcess(cmd *exec.Cmd) error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return fmt.Errorf("create formatter process job: %w", err)
	}
	closeJob := sync.OnceValue(func() error { return windows.CloseHandle(job) })
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	var pin runtime.Pinner
	pin.Pin(&limits)
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	pin.Unpin()
	if err != nil {
		return errors.Join(fmt.Errorf("configure formatter process job: %w", err), closeJob())
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &windows.SysProcAttr{}
	}
	// Assign the suspended process to the job before it can spawn children.
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED
	ready := make(chan struct{})
	cmd.Cancel = func() error {
		<-ready
		return closeJob()
	}
	if err := cmd.Start(); err != nil {
		return errors.Join(err, closeJob())
	}
	err = assignAndResume(job, uint32(cmd.Process.Pid))
	close(ready)
	if err != nil {
		return errors.Join(err, cmd.Process.Kill(), cmd.Wait(), closeJob())
	}
	return errors.Join(cmd.Wait(), closeJob())
}

func assignAndResume(job windows.Handle, pid uint32) error {
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return fmt.Errorf("open formatter process: %w", err)
	}
	defer windows.CloseHandle(process)
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		return fmt.Errorf("assign formatter process job: %w", err)
	}
	threads, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("list formatter threads: %w", err)
	}
	defer windows.CloseHandle(threads)
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(threads, &entry); err == nil; err = windows.Thread32Next(threads, &entry) {
		if entry.OwnerProcessID == pid {
			thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
			if err != nil {
				return fmt.Errorf("open formatter thread: %w", err)
			}
			defer windows.CloseHandle(thread)
			if _, err := windows.ResumeThread(thread); err != nil {
				return fmt.Errorf("resume formatter thread: %w", err)
			}
			return nil
		}
	}
	return fmt.Errorf("find formatter thread for process %d: %w", pid, err)
}
