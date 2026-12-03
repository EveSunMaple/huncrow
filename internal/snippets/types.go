// Package snippets loads and manages custom code snippets.
package snippets

import "path/filepath"

// Level identifies the source and visibility of a snippet.
type Level int

const (
	LevelBuiltin Level = iota
	LevelUser
	LevelProject
)

// Snippet is a code template with its original VS Code body. Callers own the
// slices and must synchronize shared mutations.
type Snippet struct {
	Name        string
	Prefixes    []string // At least one.
	Body        string
	Description string
	Languages   []string // Empty applies to all languages.
	Level       Level
	File        string // Absolute source path, empty for built-ins.
}

// Problem identifies a load failure. An empty Name identifies a file or
// directory rather than an individual snippet.
type Problem struct {
	File string
	Name string
	Err  error
}

// Dirs locates the user snippet directory and the optional workspace root.
type Dirs struct {
	User        string
	ProjectRoot string
}

// ProjectDir returns the project's snippet directory, or empty without a workspace.
func (d Dirs) ProjectDir() string {
	if d.ProjectRoot == "" {
		return ""
	}
	return filepath.Join(d.ProjectRoot, ".huncrow", "snippets")
}

// LevelDir returns the directory for level, or empty if unavailable.
func (d Dirs) LevelDir(level Level) string {
	switch level {
	case LevelUser:
		return d.User
	case LevelProject:
		return d.ProjectDir()
	default:
		return ""
	}
}
