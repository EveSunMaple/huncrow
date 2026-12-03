package app

import (
	"path/filepath"
	"strings"
)

// navEntry is a place the editor showed: a file and its caret.
type navEntry struct {
	Path      string
	access    documentAccess
	Line, Col int
}

// navLimit is how many places each way the history keeps.
const navLimit = 50

// navHistory is the places Back and Forward go to, as a browser's: Visit
// notes the place left for another, which Back returns to, and clears
// what Forward would go to.
type navHistory struct {
	back, forward []navEntry
}

// Visit notes from, the place left for another.
func (h *navHistory) Visit(from navEntry) {
	if from.Path == "" {
		return
	}
	if n := len(h.back); n > 0 && h.back[n-1] == from {
		h.forward = h.forward[:0]
		return
	}
	h.back = append(h.back, from)
	if len(h.back) > navLimit {
		h.back = h.back[len(h.back)-navLimit:]
	}
	h.forward = h.forward[:0]
}

// Back returns the place before cur, and keeps cur for Forward.
func (h *navHistory) Back(cur navEntry) (navEntry, bool) {
	return step(&h.back, &h.forward, cur)
}

// Forward returns the place Back left, and keeps cur for Back.
func (h *navHistory) Forward(cur navEntry) (navEntry, bool) {
	return step(&h.forward, &h.back, cur)
}

func step(from, to *[]navEntry, cur navEntry) (navEntry, bool) {
	n := len(*from)
	if n == 0 {
		return navEntry{}, false
	}
	e := (*from)[n-1]
	*from = (*from)[:n-1]
	if cur.Path != "" {
		*to = append(*to, cur)
	}
	return e, true
}

// CanBack and CanForward report whether Back and Forward have a place to
// go to.
func (h *navHistory) CanBack() bool    { return len(h.back) > 0 }
func (h *navHistory) CanForward() bool { return len(h.forward) > 0 }

// Moved follows a file or a directory moved from old to new: the places
// in it move with it.
func (h *navHistory) Moved(old, new string) {
	for _, list := range [][]navEntry{h.back, h.forward} {
		for i := range list {
			if p, ok := movedPath(list[i].Path, old, new); ok {
				list[i].Path = p
			}
		}
	}
}

// movedPath returns where path is once old moved to new: new itself, or a
// path inside it when path was inside old.
func movedPath(path, old, new string) (string, bool) {
	if path == "" || old == "" {
		return path, false
	}
	if path == old {
		return new, true
	}
	if rest, ok := strings.CutPrefix(path, old+string(filepath.Separator)); ok {
		return filepath.Join(new, rest), true
	}
	return path, false
}

// inside reports whether path is dir or inside it.
func inside(path, dir string) bool {
	if path == "" || dir == "" {
		return false
	}
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}
