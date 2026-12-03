package format

import (
	"testing"

	"github.com/Licoy/huncrow/internal/wsl"
)

func TestRunWSLPaths(t *testing.T) {
	for _, tc := range []struct {
		file, root     wsl.Target
		dir, workspace string
	}{
		{wsl.Target{Distro: "Ubuntu", LinuxPath: "/repo/a.txt"}, wsl.Target{Distro: "ubuntu", LinuxPath: "/repo"}, "/repo", "/repo"},
		{wsl.Target{Distro: "Ubuntu", LinuxPath: "/repository/sub/a.txt"}, wsl.Target{Distro: "Ubuntu", LinuxPath: "/repo"}, "/repository/sub", "/repo"},
		{wsl.Target{Distro: "Ubuntu", LinuxPath: "/repo/sub/a.txt"}, wsl.Target{Distro: "Debian", LinuxPath: "/repo"}, "/repo/sub", ""},
	} {
		target := commandTarget{}
		target.setWSLTarget(tc.file, tc.root)
		if target.dir != tc.dir || target.workspace != tc.workspace || target.filename() != "a.txt" {
			t.Fatalf("for %q in %q, got directory %q, workspace %q and filename %q",
				tc.file.LinuxPath, tc.root.LinuxPath, target.dir, target.workspace, target.filename())
		}
	}

	target := commandTarget{distro: "Ubuntu"}
	got, err := target.toolPath(`\\?\D:\Users\some folder\edit.txt`)
	if err != nil || got != "/mnt/d/Users/some folder/edit.txt" {
		t.Fatalf("toolPath = %q, %v", got, err)
	}
	if _, err := target.toolPath(`\\fileserver\share\edit.txt`); err == nil {
		t.Fatal("toolPath accepted a share with no mounted drive letter")
	}
}
