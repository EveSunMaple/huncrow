package format

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunWindowsBatch(t *testing.T) {
	job := formatterTestJob(t, "args", "${file}", "${tabSize}", "${insertSpaces}")
	job.Path = filepath.Join(job.Workspace, "filename 50% & notes!.txt")
	job.TabSize = 4
	bin := filepath.Join(job.Workspace, "node_modules", ".bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	job.Env = append(job.Env, "HUNCROW_FORMAT_HELPER_EXE="+job.Formatter.Command[0])
	copyFormatterHelper(t, job.Formatter.Command[0], filepath.Join(bin, "formatter.exe"))
	shim := filepath.Join(bin, "formatter.cmd")
	script := "@echo off\r\nsetlocal\r\n\"%HUNCROW_FORMAT_HELPER_EXE%\" %*\r\nexit /b %ERRORLEVEL%\r\n"
	if err := os.WriteFile(shim, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	job.Formatter.Command[0] = "formatter"
	if executable, err := Look(job.Env, job.Workspace, job.Formatter); err != nil || executable != shim {
		t.Fatalf("Look = %q, %v", executable, err)
	}
	got, err := Run(t.Context(), job)
	if err != nil {
		t.Fatal(err)
	}
	checkFormatterArgs(t, got, []string{job.Workspace, job.Path, "4", "false"})
}
