package format

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Licoy/huncrow/internal/settings"
)

func formatterTestJob(t *testing.T, action string, args ...string) Job {
	t.Helper()
	root := t.TempDir()
	sub := filepath.Join(root, "sub folder")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	command := append([]string{os.Args[0], "-test.run=^TestRunHelper$", "--", action}, args...)
	return Job{
		Name: "test-formatter", Workspace: root, Path: filepath.Join(sub, "file name.txt"), Text: "unchanged\n",
		Env:       append(os.Environ(), "HUNCROW_FORMAT_HELPER=1", "HUNCROW_FORMAT_VALUE=", "GORACE=atexit_sleep_ms=0"),
		Formatter: settings.Formatter{Command: command},
	}
}

func checkFormatterArgs(t *testing.T, raw string, want []string) {
	t.Helper()
	var got []string
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("decode formatter arguments: %v", err)
	}
	if len(got) > 0 && len(want) > 0 {
		// macOS may report a canonical /private/... directory as cwd.
		if dir, err := filepath.EvalSymlinks(got[0]); err == nil {
			got[0] = dir
		}
		if dir, err := filepath.EvalSymlinks(want[0]); err == nil {
			want[0] = dir
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("formatter args = %q; want %q", got, want)
	}
}

func copyFormatterHelper(t *testing.T, source, dest string) {
	t.Helper()
	contents, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, contents, 0o700); err != nil {
		t.Fatal(err)
	}
}

func TestRunHelper(t *testing.T) {
	if os.Getenv("HUNCROW_FORMAT_HELPER") != "1" {
		return
	}
	separator := slices.Index(os.Args, "--")
	if separator < 0 || separator+1 >= len(os.Args) {
		t.Fatal("formatter helper action missing")
	}
	action, args := os.Args[separator+1], os.Args[separator+2:]
	switch action {
	case "echo":
		body, err := io.ReadAll(os.Stdin)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Print(os.Getenv("HUNCROW_FORMAT_VALUE") + ":" + string(body))
	case "proxy-env", "proxy-fail", "proxy-truncated", "proxy-overlong", "proxy-interrupted", "proxy-timeout", "proxy-signal", "proxy-stderr":
		proxyFormatterTestProcess(t, action, args)
	case "args":
		dir, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if err := json.NewEncoder(os.Stdout).Encode(append([]string{dir}, args...)); err != nil {
			t.Fatal(err)
		}
	case "rewrite", "rewrite-fail", "rewrite-large":
		rewriteFormatterFile(t, action, args)
	case "empty":
	case "fail":
		fmt.Print("ignore me")
		fmt.Fprint(os.Stderr, "head"+strings.Repeat("x", stderrTailSize*2)+"tail\n")
		os.Exit(17)
	case "crlf":
		fmt.Print("甲\r\n乙\r\n")
	case "invalid":
		os.Stdout.Write([]byte{0xff})
	case "large":
		chunk := make([]byte, 32<<10)
		for i := 0; i <= maxOutputSize/len(chunk); i++ {
			if _, err := os.Stdout.Write(chunk); err != nil {
				t.Fatal(err)
			}
		}
	case "wait":
		time.Sleep(20 * time.Second)
	case "start-child", "orphan-child":
		startFormatterChild(t, action, args[0])
	case "wait-child":
		formatterWaitChild(t, args[0])
	default:
		t.Fatalf("unknown formatter test action %q", action)
	}
	os.Exit(0)
}

func startFormatterChild(t *testing.T, action, path string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestRunHelper$", "--", "wait-child", path)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if action == "orphan-child" {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(path); err == nil {
				os.Exit(17)
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("formatter descendant never started")
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func rewriteFormatterFile(t *testing.T, action string, args []string) {
	t.Helper()
	filename, base, dir, workspace := args[0], args[1], args[2], args[3]
	if base != filepath.Base(filename) || dir != filepath.Dir(filename) {
		t.Fatalf("file placeholders refer to different files: %q", args)
	}
	if err := os.WriteFile(filepath.Join(workspace, "temp-path"), []byte(filename), 0o600); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, append([]byte("formatted\r\n"), body...), 0o600); err != nil {
		t.Fatal(err)
	}
	if action == "rewrite-fail" {
		os.Exit(17)
	}
	if action == "rewrite-large" {
		if err := os.Truncate(filename, maxOutputSize+1); err != nil {
			t.Fatal(err)
		}
	}
}

func formatterWaitChild(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path + ".release"); err == nil {
			if err := os.WriteFile(path+".leaked", nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}
