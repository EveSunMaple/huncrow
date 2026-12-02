package app

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui/editor"
)

// astroLanguage is the syntax language of Astro components. MyGo does not
// list Astro, so its markup is highlighted with MyGo's Svelte tokenizer,
// which already handles HTML, {...} expressions, <script> and <style>.
var astroLanguage = newAstroLanguage()

const (
	// astroFrontmatterState marks a line inside Astro's frontmatter fence.
	// The low bits hold the TypeScript tokenizer's state.
	astroFrontmatterState = uint64(1) << 63
	// astroStartedState marks that the first line was read, so a later line
	// of dashes does not open frontmatter again. MyGo's markup tokenizer
	// state uses bits 0-55, leaving both bits free.
	astroStartedState = uint64(1) << 62
)

func newAstroLanguage() *editor.Language {
	svelte := editor.LanguageFor("component.svelte")
	typescript := editor.LanguageFor("component.ts")
	if svelte == nil {
		svelte = editor.LanguageFor("component.html")
	}
	if svelte == nil || typescript == nil {
		return nil
	}
	return &editor.Language{
		Name:           "Astro",
		Extensions:     []string{".astro"},
		BlockComment:   [2]string{"<!--", "-->"},
		Brackets:       append([]editor.BracketPair(nil), svelte.Brackets...),
		AutoClose:      append([]editor.BracketPair(nil), svelte.AutoClose...),
		IncreaseIndent: svelte.IncreaseIndent,
		DecreaseIndent: svelte.DecreaseIndent,
		WordChars:      svelte.WordChars,
		TabSize:        svelte.TabSize,
		Tokenizer:      astroTokenizer{markup: svelte.Tokenizer, typescript: typescript.Tokenizer},
	}
}

// astroTokenizer reads Astro files: the frontmatter between the opening
// and closing --- lines is TypeScript, and the rest is Svelte-like markup.
type astroTokenizer struct {
	markup     editor.Tokenizer
	typescript editor.Tokenizer
}

func (t astroTokenizer) Tokenize(line string, state uint64, tokens []editor.Token) ([]editor.Token, uint64) {
	if state&astroFrontmatterState != 0 {
		if astroFence(line) {
			return append(tokens, editor.Token{End: len(line), Kind: editor.TokenMeta}), astroStartedState
		}
		tokens, inner := t.typescript.Tokenize(line, state&^astroFrontmatterState, tokens)
		return tokens, astroFrontmatterState | inner
	}
	if state&astroStartedState == 0 && astroFence(line) {
		return append(tokens, editor.Token{End: len(line), Kind: editor.TokenMeta}), astroFrontmatterState
	}
	tokens, inner := t.markup.Tokenize(line, state&^astroStartedState, tokens)
	return tokens, astroStartedState | inner
}

// astroFence reports whether line is a frontmatter fence.
func astroFence(line string) bool {
	return strings.TrimSpace(line) == "---"
}

// languageForPath returns the syntax language of path, including Astro.
func languageForPath(path string) *editor.Language {
	if astroLanguage != nil && strings.EqualFold(filepath.Ext(path), ".astro") {
		return astroLanguage
	}
	return editor.LanguageFor(path)
}

// languageForText returns the syntax language of path or, failing that,
// its #! line, including Astro.
func languageForText(path, text string) *editor.Language {
	if astroLanguage != nil && strings.EqualFold(filepath.Ext(path), ".astro") {
		return astroLanguage
	}
	return editor.LanguageForText(path, text)
}
