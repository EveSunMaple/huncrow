package colortheme

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const maxThemeFileBytes = 8 << 20

// ponytail: one process-wide lock keeps directory scans from seeing a pack
// that is still publishing or being rolled back.
var themeFilesMu sync.RWMutex

// ParseThemeFile parses Huncrow and VS Code themes from JSON or JSONC. Use
// LoadFile when a theme references other files on disk.
func ParseThemeFile(data []byte, fallbackName string) (Theme, error) {
	return parseThemeData(data, fallbackName, fallbackName, nil)
}

func parseThemeData(data []byte, location, fallbackName string, read vscodeReferenceReader) (Theme, error) {
	fallbackName = strings.TrimSpace(fallbackName)
	if fallbackName == "" {
		fallbackName = "Theme"
	}
	if !isTextMateTheme(data) {
		var fields map[string]json.RawMessage
		if err := unmarshalJSONC(data, &fields); err != nil {
			return Theme{}, fmt.Errorf("parse theme%s: %w", themeLocationSuffix(location, " "), err)
		}
		format, _ := jsonString(fields["format"])
		if format == "huncrow" || fields["light"] != nil || fields["dark"] != nil || fields["palette"] != nil {
			theme, err := parseCustomTheme(fields, fallbackName)
			if err != nil {
				return Theme{}, fmt.Errorf("parse theme%s: %w", themeLocationSuffix(location, " "), err)
			}
			return theme, nil
		}
	}
	theme, err := parseVSCode(data, location, fallbackName, "", read)
	if err == nil {
		theme.ID = "user:" + safeThemeSlug(theme.Name)
	}
	return theme, err
}

func isRemoteThemeLocation(location string) bool {
	return strings.HasPrefix(location, "https://") || strings.HasPrefix(location, "http://")
}

// Redirect locations may contain proxy or server diagnostics. Keep URLs for
// resolution and cycle detection without displaying them in parse errors.
func themeLocationSuffix(location, prefix string) string {
	if isRemoteThemeLocation(location) {
		return ""
	}
	return fmt.Sprintf("%s%q", prefix, location)
}

// LoadFile reads a theme file and resolves VS Code references relative to the
// referring file's directory.
func LoadFile(path string) (Theme, error) {
	themeFilesMu.RLock()
	defer themeFilesMu.RUnlock()
	return loadFile(path)
}

func loadFile(path string) (Theme, error) {
	location, err := filepath.EvalSymlinks(path)
	if err != nil {
		return Theme{}, err
	}
	location, err = filepath.Abs(location)
	if err != nil {
		return Theme{}, err
	}
	data, err := readThemeFile(location, maxThemeFileBytes)
	if err != nil {
		return Theme{}, err
	}
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	theme, err := parseThemeData(data, location, name, readDiskReference)
	if err == nil {
		theme.FilePath = path
	}
	return theme, err
}

func readDiskReference(location, reference string) ([]byte, string, error) {
	if reference == "" || os.IsPathSeparator(reference[0]) || strings.HasPrefix(reference, "\\") || strings.ContainsAny(reference, ":\x00") {
		return nil, "", fmt.Errorf("expected a relative file path, got %q", reference)
	}
	// Preserve the order of symlink resolution and parent traversal.
	resolved, err := filepath.EvalSymlinks(filepath.Dir(location) + string(filepath.Separator) + reference)
	if err != nil {
		return nil, "", err
	}
	data, err := readThemeFile(resolved, maxThemeFileBytes)
	return data, resolved, err
}

// LoadDir scans the top level of dir for .json theme files. A missing
// directory yields no themes or warnings.
func LoadDir(dir string) ([]Theme, []Warning) {
	themeFilesMu.RLock()
	defer themeFilesMu.RUnlock()
	return loadDir(dir)
}

func loadDir(dir string) ([]Theme, []Warning) {
	if dir == "" {
		return nil, nil
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return nil, []Warning{{File: dir, Msg: err.Error()}}
	}
	dir = absolute
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, []Warning{{File: dir, Msg: err.Error()}}
	}
	return loadThemeEntries(dir, entries)
}

func loadThemeEntries(dir string, entries []os.DirEntry) ([]Theme, []Warning) {
	var themes []Theme
	var warnings []Warning
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		theme, err := loadFile(path)
		if err != nil {
			warnings = append(warnings, Warning{File: path, Msg: err.Error()})
			continue
		}
		themes = append(themes, theme)
	}
	return themes, warnings
}

func readThemeFile(path string, limit int64) (_ []byte, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("theme file %q is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	data, err := readThemePayload(f, limit)
	if err != nil {
		return nil, fmt.Errorf("read theme file %q: %w", path, err)
	}
	return data, nil
}

func readThemePayload(reader io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = payloadTooLarge(limit)
	}
	return data, err
}

type payloadTooLarge int64

func (limit payloadTooLarge) Error() string {
	return fmt.Sprintf("theme payload exceeds %d bytes", limit)
}
