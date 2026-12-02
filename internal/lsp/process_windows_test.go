//go:build windows

package lsp

import (
	"os/exec"
	"testing"

	"golang.org/x/sys/windows"
)

func TestHideConsole(t *testing.T) {
	cmd := exec.Command("cmd.exe")
	hideConsole(cmd)
	if cmd.SysProcAttr == nil || cmd.SysProcAttr.CreationFlags&windows.CREATE_NO_WINDOW == 0 {
		t.Fatalf("hideConsole flags = %+v, want CREATE_NO_WINDOW", cmd.SysProcAttr)
	}
}
