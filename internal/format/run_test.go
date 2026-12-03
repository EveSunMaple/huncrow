package format

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRunStdin(t *testing.T) {
	job := formatterTestJob(t, "echo")
	job.Formatter.Input = "stdin"
	job.Env = append(job.Env, "HUNCROW_FORMAT_VALUE=base")
	job.Formatter.Env = map[string]string{"HUNCROW_FORMAT_VALUE": "override"}
	got, err := Run(t.Context(), job)
	if err != nil || got != "override:"+job.Text {
		t.Fatalf("Run = %q, %v", got, err)
	}
	if slices.Contains(job.Env, "HUNCROW_FORMAT_VALUE=override") {
		t.Fatal("Run changed the base environment")
	}
}

func TestRunPlaceholdersAndDirectory(t *testing.T) {
	for _, tc := range []struct {
		name      string
		workspace func(string) string
		workdir   func(string) string
	}{
		{"within workspace", func(root string) string { return root }, func(root string) string { return root }},
		{"outside workspace", func(root string) string { return root + "-other" }, func(root string) string { return filepath.Join(root, "sub folder") }},
		{"no workspace", func(string) string { return "" }, func(root string) string { return filepath.Join(root, "sub folder") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := formatterTestJob(t, "args", "f=${file}", "${fileBasename}:${fileBasename}",
				"${fileDirname}", "${workspaceFolder}", "${tabSize}", "${insertSpaces}")
			root := job.Workspace
			job.Workspace = tc.workspace(root)
			job.InsertSpaces = true
			job.TabSize = 8
			got, err := Run(t.Context(), job)
			if err != nil {
				t.Fatal(err)
			}
			want := []string{tc.workdir(root), "f=" + job.Path, "file name.txt:file name.txt",
				filepath.Dir(job.Path), job.Workspace, "8", "true"}
			checkFormatterArgs(t, got, want)
		})
	}
}

func TestRunFile(t *testing.T) {
	for _, action := range []string{"rewrite", "rewrite-fail", "rewrite-large"} {
		t.Run(action, func(t *testing.T) {
			job := formatterTestJob(t, action, "${file}", "${fileBasename}", "${fileDirname}", "${workspaceFolder}")
			job.Formatter.Input = "file"
			if err := os.WriteFile(job.Path, []byte("on disk"), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := Run(t.Context(), job)
			switch action {
			case "rewrite":
				if err != nil || got != "formatted\n"+job.Text {
					t.Fatalf("Run = %q, %v", got, err)
				}
			case "rewrite-fail":
				var e *RunError
				if !errors.As(err, &e) || e.ExitCode != 17 {
					t.Fatalf("Run = %q, %v", got, err)
				}
			case "rewrite-large":
				if !errors.Is(err, errOutputTooLarge) {
					t.Fatalf("Run = %q, %v", got, err)
				}
			}
			raw, err := os.ReadFile(filepath.Join(job.Workspace, "temp-path"))
			if err != nil {
				t.Fatal(err)
			}
			tempFile := string(raw)
			if filepath.Base(tempFile) != filepath.Base(job.Path) || tempFile == job.Path {
				t.Fatalf("invalid temporary path %q for %q", tempFile, job.Path)
			}
			if _, err := os.Stat(filepath.Dir(tempFile)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("temporary directory still exists: %v", err)
			}
			original, err := os.ReadFile(job.Path)
			if err != nil || string(original) != "on disk" {
				t.Fatalf("original file = %q, %v", original, err)
			}
		})
	}
}

func TestRunOutput(t *testing.T) {
	for _, tc := range []struct {
		name, action, text, want, errPart string
		empty                             bool
	}{
		{name: "CRLF", action: "crlf", want: "甲\n乙\n"},
		{name: "invalid UTF8", action: "invalid", errPart: "not valid UTF-8"},
		{name: "empty output", action: "empty", empty: true, text: "data"},
		{name: "blank input", action: "empty", text: " \t\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			job := formatterTestJob(t, tc.action)
			job.Text = tc.text
			got, err := Run(t.Context(), job)
			switch {
			case tc.empty:
				if !errors.Is(err, ErrEmptyOutput) {
					t.Fatalf("Run error = %v", err)
				}
			case tc.errPart != "":
				if err == nil || !strings.Contains(err.Error(), tc.errPart) {
					t.Fatalf("Run error = %v", err)
				}
			case err != nil:
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("Run text = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRunOutputLimit(t *testing.T) {
	job := formatterTestJob(t, "large")
	job.Formatter.Input = "file" // Count stdout even when the returned output comes from the file.
	if _, err := Run(t.Context(), job); !errors.Is(err, errOutputTooLarge) {
		t.Fatalf("Run error = %v", err)
	}

	out := limitedOutput{limit: 4, cancel: func() {}}
	if n, err := out.Write([]byte("abcd")); n != 4 || err != nil {
		t.Fatalf("at limit: %d, %v", n, err)
	}
	if _, err := out.Write([]byte("e")); !errors.Is(err, errOutputTooLarge) || out.buf.String() != "abcd" {
		t.Fatalf("over limit: %q, %v", out.buf.String(), err)
	}
}

func TestRunNonzeroExit(t *testing.T) {
	job := formatterTestJob(t, "fail")
	got, err := Run(t.Context(), job)
	var e *RunError
	if got != "" || !errors.As(err, &e) || e.Name != job.Name || e.ExitCode != 17 {
		t.Fatalf("Run = %q, %#v", got, err)
	}
	if len(e.Stderr) != stderrTailSize || !strings.HasSuffix(e.Stderr, "tail\n") || strings.Contains(e.Stderr, "head") {
		t.Fatalf("unexpected stderr tail, len %d", len(e.Stderr))
	}
	var exit *exec.ExitError
	if !errors.As(e, &exit) || !strings.Contains(e.Error(), "tail") {
		t.Fatalf("unwrapped error or displayed stderr missing: %v", e)
	}
}

func TestRunTimeout(t *testing.T) {
	job := formatterTestJob(t, "wait")
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, err := Run(ctx, job); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run error = %v", err)
	}
}

func TestRunCancellation(t *testing.T) {
	started := filepath.Join(t.TempDir(), "started")
	job := formatterTestJob(t, "start-child", started)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := Run(ctx, job)
		done <- err
	}()
	deadline := time.After(8 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		select {
		case <-deadline:
			t.Fatal("formatter descendant never started")
		case err := <-done:
			t.Fatalf("formatter returned before the test canceled it: %v", err)
		case <-tick.C:
		}
	}

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return after cancellation")
	}
	checkFormatterChildStopped(t, started)
}

func TestRunCleansUpChildAfterNonzeroExit(t *testing.T) {
	started := filepath.Join(t.TempDir(), "started")
	job := formatterTestJob(t, "orphan-child", started)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	_, err := Run(ctx, job)
	var failure *RunError
	if !errors.As(err, &failure) || failure.ExitCode != 17 || ctx.Err() != nil {
		t.Fatalf("Run error = %v", err)
	}
	checkFormatterChildStopped(t, started)
}

func checkFormatterChildStopped(t *testing.T, started string) {
	t.Helper()
	// The child inherits the formatter pipes. If WaitDelay simply closed the
	// pipes without terminating the child, it would still answer this signal.
	if err := os.WriteFile(started+".release", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	if _, err := os.Stat(started + ".leaked"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("formatter child survived cancellation: %v", err)
	}
}

func TestRunAndLookPreferWorkspaceTool(t *testing.T) {
	job := formatterTestJob(t, "echo")
	name := "huncrow-format-test"
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	binDir := t.TempDir()
	workspaceBin := filepath.Join(job.Workspace, "node_modules", ".bin")
	for _, dir := range []string{binDir, workspaceBin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		copyFormatterHelper(t, job.Formatter.Command[0], filepath.Join(dir, name+suffix))
	}
	job.Env = append(job.Env, "PATH="+t.TempDir())
	job.Formatter.Env = map[string]string{"PATH": binDir}
	job.Formatter.Command[0] = name
	workspaceTool := filepath.Join(workspaceBin, name+suffix)
	pathTool := filepath.Join(binDir, name+suffix)
	for _, want := range []string{workspaceTool, pathTool} {
		executable, err := Look(job.Env, job.Workspace, job.Formatter)
		if err != nil || executable != want {
			t.Fatalf("Look = %q, %v; want %q", executable, err, want)
		}
		got, err := Run(t.Context(), job)
		if err != nil || got != ":"+job.Text {
			t.Fatalf("Run = %q, %v", got, err)
		}
		if err := os.Remove(want); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Look(job.Env, job.Workspace, job.Formatter); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("Look missing tool error = %v", err)
	}
	if _, err := Run(t.Context(), job); !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("Run missing tool error = %v", err)
	}
}
