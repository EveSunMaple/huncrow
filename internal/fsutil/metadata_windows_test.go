package fsutil

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWriteFileAtomicPreservesACLAndStream(t *testing.T) {
	t.Run("ordinary", func(t *testing.T) { testPreservesACLAndStream(t, false) })
	t.Run("rooted", func(t *testing.T) { testPreservesACLAndStream(t, true) })
}

func testPreservesACLAndStream(t *testing.T, rooted bool) {
	path := filepath.Join(t.TempDir(), "data")
	testWriteAtomic(t, path, []byte("old"), 0o600, rooted)
	const flags = windows.DACL_SECURITY_INFORMATION
	original, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, flags)
	if err != nil {
		t.Fatal(err)
	}
	originalControl, _, err := original.Control()
	if err != nil {
		t.Fatal(err)
	}
	originalSDDL := original.String()
	_, originalACEs, hasACEs := strings.Cut(originalSDDL, "(")
	const privateDACL = windows.SE_DACL_PRESENT | windows.SE_DACL_PROTECTED
	if originalControl&privateDACL != privateDACL || !hasACEs || strings.Contains(originalACEs, ";;;WD)") {
		t.Fatalf("private destination DACL = %q (control %#x)", originalSDDL, originalControl)
	}

	stream := path + ":huncrow"
	if err := os.WriteFile(stream, []byte("original stream"), 0o600); err != nil {
		t.Fatal(err)
	}
	testWriteAtomic(t, path, []byte("new content"), 0o644, rooted)
	assertFile(t, path, "new content", 0o600)
	assertFile(t, stream, "original stream", 0o600)
	current, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, flags)
	if err != nil {
		t.Fatal(err)
	}
	currentControl, _, err := current.Control()
	if err != nil {
		t.Fatal(err)
	}
	currentSDDL := current.String()
	_, currentACEs, hasACEs := strings.Cut(currentSDDL, "(")
	// SetSecurityInfo can add SE_DACL_AUTO_INHERITED when applying the inheritance model.
	// https://learn.microsoft.com/en-us/windows/win32/secauthz/automatic-propagation-of-inheritable-aces
	if !hasACEs || currentACEs != originalACEs ||
		(currentControl != originalControl && currentControl != originalControl|windows.SE_DACL_AUTO_INHERITED) {
		t.Fatalf("DACL after replacing file = %q (control %#x), want %q (control %#x with optional AI addition)",
			currentSDDL, currentControl, originalSDDL, originalControl)
	}
}

func TestWriteFileAtomicNewSharedFileInheritsACL(t *testing.T) {
	for _, rooted := range []bool{false, true} {
		dir := t.TempDir()
		reference := filepath.Join(dir, "reference")
		if err := os.WriteFile(reference, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "data")
		testWriteAtomic(t, path, []byte("shared"), 0o644, rooted)
		assertFile(t, path, "shared", 0o644)
		assertEntries(t, dir, 2)

		want, wantControl := windowsDACL(t, reference)
		got, gotControl := windowsDACL(t, path)
		if gotControl&windows.SE_DACL_PROTECTED != 0 || got != want || gotControl != wantControl {
			t.Errorf("rooted=%v: DACL of new shared file = %q (control %#x), want inherited %q (control %#x)",
				rooted, got, gotControl, want, wantControl)
		}

		// Replacing a file that inherits its DACL (for example one created from the
		// file tree) keeps the inherited DACL instead of the private staging one.
		testWriteAtomic(t, reference, []byte("replaced"), 0o600, rooted)
		assertFile(t, reference, "replaced", 0o600)
		got, gotControl = windowsDACL(t, reference)
		if got != want || gotControl&^windows.SE_DACL_AUTO_INHERITED != wantControl&^windows.SE_DACL_AUTO_INHERITED {
			t.Errorf("rooted=%v: DACL after replacing inherited file = %q (control %#x), want %q (control %#x)",
				rooted, got, gotControl, want, wantControl)
		}
	}
}

func windowsDACL(t *testing.T, path string) (string, windows.SECURITY_DESCRIPTOR_CONTROL) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	control, _, err := sd.Control()
	if err != nil {
		t.Fatal(err)
	}
	// Compare only the DACL; the owner and group are not part of inheritance.
	sddl := sd.String()
	if i := strings.Index(sddl, "D:"); i >= 0 {
		sddl = sddl[i:]
	}
	return sddl, control
}

func TestSetWindowsSecurityDropsUnassignableIdentity(t *testing.T) {
	const (
		owner = windows.OWNER_SECURITY_INFORMATION
		group = windows.GROUP_SECURITY_INFORMATION
		dacl  = windows.DACL_SECURITY_INFORMATION
	)
	tests := []struct {
		name   string
		reject map[windows.SECURITY_INFORMATION]error
		want   []windows.SECURITY_INFORMATION
		err    error
	}{
		{name: "assignable", want: []windows.SECURITY_INFORMATION{owner | group | dacl}},
		{
			name:   "owner",
			reject: map[windows.SECURITY_INFORMATION]error{owner: windows.ERROR_INVALID_OWNER},
			want:   []windows.SECURITY_INFORMATION{owner | group | dacl, group | dacl},
		},
		{
			name: "owner and group",
			reject: map[windows.SECURITY_INFORMATION]error{
				owner: windows.ERROR_INVALID_OWNER, group: windows.ERROR_INVALID_PRIMARY_GROUP,
			},
			want: []windows.SECURITY_INFORMATION{owner | group | dacl, group | dacl, dacl},
		},
		{
			name:   "other error",
			reject: map[windows.SECURITY_INFORMATION]error{dacl: windows.ERROR_ACCESS_DENIED},
			want:   []windows.SECURITY_INFORMATION{owner | group | dacl},
			err:    windows.ERROR_ACCESS_DENIED,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls []windows.SECURITY_INFORMATION
			err := setWindowsSecurity(owner|group|dacl, func(flags windows.SECURITY_INFORMATION) error {
				calls = append(calls, flags)
				for _, flag := range []windows.SECURITY_INFORMATION{owner, group, dacl} {
					if flags&flag != 0 && tt.reject[flag] != nil {
						return tt.reject[flag]
					}
				}
				return nil
			})
			if err != tt.err {
				t.Fatalf("err = %v, want %v", err, tt.err)
			}
			if !slices.Equal(calls, tt.want) {
				t.Fatalf("calls = %#x, want %#x", calls, tt.want)
			}
		})
	}
}
