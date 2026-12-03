package keymap

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrProfileName      = errors.New("profile name must contain 1 to 64 characters after trimming")
	ErrProfileDuplicate = errors.New("profile name already exists")
	ErrProfileNotFound  = errors.New("profile not found")
)

// Profile is a saved custom shortcut layout. Callers must synchronize
// concurrent mutations of Bindings.
type Profile struct {
	ID       string
	Name     string
	Base     Preset
	Bindings []Binding
	Saved    time.Time
}

// Profiles stores custom presets as JSON files in Dir (<UserData>/keymaps).
// Its methods are safe for concurrent use in one process. Set Dir before use.
type Profiles struct{ Dir string }

type profileDocument struct {
	Name     string          `json:"name"`
	Base     Preset          `json:"base"`
	Saved    time.Time       `json:"saved"`
	Bindings json.RawMessage `json:"bindings"`
}

// List sorts profiles by name, ignoring case. It returns valid profiles together
// with a joined error identifying each unreadable or invalid JSON file.
// A missing directory is an empty store. An unreadable directory fails the list.
func (s *Profiles) List() ([]Profile, error) {
	keymapFilesMu.Lock()
	defer keymapFilesMu.Unlock()
	profiles, problems, err := s.list()
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(profiles, func(a, b Profile) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return profiles, problems
}

// Save writes a JSON snapshot of the base and binding entries to Dir.
// The snapshot omits comments from the original JSONC.
// Name checks use valid, readable profiles. List reports file problems.
func (s *Profiles) Save(name string, base Preset, bindings []Binding) (Profile, error) {
	keymapFilesMu.Lock()
	defer keymapFilesMu.Unlock()
	profiles, _, err := s.list()
	if err != nil {
		return Profile{}, err
	}
	return s.save(Profile{Name: name, Base: base, Bindings: bindings}, profiles)
}

func (s *Profiles) save(p Profile, profiles []Profile) (Profile, error) {
	name, err := availableProfileName(p, profiles)
	if err != nil {
		return Profile{}, err
	}
	if err := validateProfileBase(p.Base); err != nil {
		return Profile{}, err
	}
	p.Name = name
	p.Bindings = append([]Binding{}, p.Bindings...)
	p.Saved = time.Now().UTC()
	p.ID = fmt.Sprintf("%d-%s", p.Saved.UnixNano(), strings.ToLower(rand.Text()))
	if err := writeProfile(filepath.Join(s.Dir, p.ID+".json"), p, nil); err != nil {
		return Profile{}, err
	}
	return p, nil
}

// Rename changes the display name while retaining the profile's ID and snapshot.
// Name checks use valid, readable profiles. List reports file problems.
func (s *Profiles) Rename(id, name string) (Profile, error) {
	keymapFilesMu.Lock()
	defer keymapFilesMu.Unlock()
	path, err := s.profilePath(id)
	if err != nil {
		return Profile{}, err
	}
	p, data, err := readProfile(path, id)
	if err != nil {
		return Profile{}, profileLookupError(id, err)
	}
	profiles, _, err := s.list()
	if err != nil {
		return Profile{}, err
	}
	p.Name = name
	p.Name, err = availableProfileName(p, profiles)
	if err != nil {
		return Profile{}, err
	}
	if err := writeProfile(path, p, data); err != nil {
		return Profile{}, err
	}
	return p, nil
}

// Delete removes the regular file with the given profile ID.
func (s *Profiles) Delete(id string) error {
	keymapFilesMu.Lock()
	defer keymapFilesMu.Unlock()
	path, err := s.profilePath(id)
	if err != nil {
		return err
	}
	if err := checkKeymapFile(path); err != nil {
		return profileLookupError(id, err)
	}
	return profileLookupError(id, os.Remove(path))
}

// list reports individual file problems separately from directory errors.
// Only valid snapshots participate in name and binding comparisons.
func (s *Profiles) list() (profiles []Profile, problems, err error) {
	if s.Dir == "" {
		return nil, nil, errors.New("profiles directory is empty")
	}
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), ".json")
		if !ok {
			continue
		}
		path, err := s.profilePath(id)
		if err != nil {
			problems = errors.Join(problems, fmt.Errorf("profile file %q: %w", entry.Name(), err))
			continue
		}
		profile, _, err := readProfile(path, id)
		if err != nil {
			problems = errors.Join(problems, err)
			continue
		}
		profiles = append(profiles, profile)
	}
	return profiles, problems, nil
}

func (s *Profiles) profilePath(id string) (string, error) {
	leaf := id + ".json"
	if id == "" || strings.Trim(id, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" || !filepath.IsLocal(leaf) {
		return "", fmt.Errorf("%w: invalid ID %q", ErrProfileNotFound, id)
	}
	if s.Dir == "" {
		return "", errors.New("profiles directory is empty")
	}
	return filepath.Join(s.Dir, leaf), nil
}

func profileLookupError(id string, err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %q: %w", ErrProfileNotFound, id, err)
	}
	return err
}

func checkKeymapFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return &fs.PathError{Op: "check regular file", Path: path, Err: fs.ErrInvalid}
	}
	return nil
}

func availableProfileName(p Profile, profiles []Profile) (string, error) {
	name, err := trimProfileName(p.Name)
	if err != nil {
		return "", err
	}
	for _, existing := range profiles {
		if existing.ID != p.ID && strings.EqualFold(existing.Name, name) {
			return "", fmt.Errorf("%w: %q", ErrProfileDuplicate, name)
		}
	}
	return name, nil
}

func trimProfileName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 64 {
		return "", ErrProfileName
	}
	return name, nil
}

func validateProfileBase(base Preset) error {
	if !slices.Contains(Presets(), base) {
		return fmt.Errorf("invalid built-in keymap preset %q", base)
	}
	return nil
}

func readProfile(path, id string) (Profile, []byte, error) {
	if err := checkKeymapFile(path); err != nil {
		return Profile{}, nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Profile{}, nil, err
	}
	p, err := decodeProfile(data)
	if err != nil {
		return Profile{}, nil, fmt.Errorf("parse profile %q: %w", path, err)
	}
	p.ID = id
	return p, data, nil
}

func decodeProfile(data []byte) (Profile, error) {
	var doc profileDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return Profile{}, err
	}
	name, err := trimProfileName(doc.Name)
	if err != nil {
		return Profile{}, err
	}
	if err := validateProfileBase(doc.Base); err != nil {
		return Profile{}, err
	}
	if doc.Saved.IsZero() {
		return Profile{}, errors.New("profile has no saved time")
	}
	bindings, err := decodeUserBindings(doc.Bindings)
	if err != nil {
		return Profile{}, err
	}
	return Profile{Name: name, Base: doc.Base, Bindings: bindings, Saved: doc.Saved}, nil
}

func writeProfile(path string, p Profile, original []byte) error {
	bindings, err := json.Marshal(storedBindings(p.Bindings))
	if err != nil {
		return err
	}
	doc := profileDocument{Name: p.Name, Base: p.Base, Saved: p.Saved, Bindings: bindings}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := writeUserBindings(path, original, append(data, '\n')); err != nil {
		return fmt.Errorf("write profile %q: %w", path, err)
	}
	return nil
}
