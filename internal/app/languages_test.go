package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"
)

// tokenKindAt returns the kind of the token covering byte offset in tokens.
func tokenKindAt(tokens []editor.Token, offset int) (editor.TokenKind, bool) {
	for _, token := range tokens {
		if offset < token.End {
			return token.Kind, true
		}
	}
	return editor.TokenText, false
}

func TestLanguageForPathRecognizesAstro(t *testing.T) {
	for _, path := range []string{"src/pages/index.astro", `C:\proj\index.ASTRO`, "component.Astro"} {
		if got := languageForPath(path); got == nil || got.Name != "Astro" {
			t.Errorf("languageForPath(%q) = %v; want Astro", path, got)
		}
	}
	if got := languageForPath("src/App.svelte"); got == nil || got.Name != "Svelte" {
		t.Errorf("languageForPath(svelte) = %v; want Svelte", got)
	}
	if got := languageForPath("main.go"); got == nil || got.Name != "Go" {
		t.Errorf("languageForPath(go) = %v; want Go", got)
	}
	if got := languageForText("index.astro", ""); got == nil || got.Name != "Astro" {
		t.Errorf("languageForText(astro) = %v; want Astro", got)
	}
	if got := languageForText("run", "#!/usr/bin/env node\n"); got == nil || got.Name != "JavaScript" {
		t.Errorf("languageForText(shebang) = %v; want JavaScript", got)
	}
}

func TestAstroTokenizerFrontmatterAndMarkup(t *testing.T) {
	tokenize := astroLanguage.Tokenizer.Tokenize
	var tokens []editor.Token
	var state uint64

	tokens, state = tokenize("---", state, nil)
	if len(tokens) != 1 || tokens[0].End != 3 || tokens[0].Kind != editor.TokenMeta {
		t.Fatalf("opening fence tokens = %+v; want one meta token", tokens)
	}
	if state&astroFrontmatterState == 0 {
		t.Fatalf("opening fence state %#x; want frontmatter state", state)
	}

	line := `import Layout from "../layouts/Layout.astro";`
	tokens, state = tokenize(line, state, nil)
	if kind, ok := tokenKindAt(tokens, 0); !ok || kind != editor.TokenKeyword {
		t.Errorf("frontmatter import kind = %v; want keyword", kind)
	}
	if quote := strings.Index(line, `"`); quote >= 0 {
		if kind, ok := tokenKindAt(tokens, quote); !ok || kind != editor.TokenString {
			t.Errorf("frontmatter string kind = %v; want string", kind)
		}
	}
	line = "const n = 42;"
	tokens, state = tokenize(line, state, nil)
	if kind, ok := tokenKindAt(tokens, 10); !ok || kind != editor.TokenNumber {
		t.Errorf("frontmatter number kind = %v; want number", kind)
	}

	tokens, state = tokenize("---", state, nil)
	if len(tokens) != 1 || tokens[0].End != 3 || tokens[0].Kind != editor.TokenMeta {
		t.Fatalf("closing fence tokens = %+v; want one meta token", tokens)
	}
	if state&astroFrontmatterState != 0 || state&astroStartedState == 0 {
		t.Fatalf("closing fence state %#x; want markup state", state)
	}

	line = `<h1 class="title">{title}</h1>`
	tokens, state = tokenize(line, state, nil)
	if kind, ok := tokenKindAt(tokens, 1); !ok || kind != editor.TokenTag {
		t.Errorf("markup tag kind = %v; want tag", kind)
	}
	if kind, ok := tokenKindAt(tokens, strings.Index(line, "class")); !ok || kind != editor.TokenAttribute {
		t.Errorf("markup attribute kind = %v; want attribute", kind)
	}
	brace := strings.Index(line, "{")
	if kind, ok := tokenKindAt(tokens, brace); !ok || kind != editor.TokenPunctuation {
		t.Errorf("expression brace kind = %v; want punctuation", kind)
	}
	if kind, ok := tokenKindAt(tokens, brace+1); !ok || kind != editor.TokenVariable {
		t.Errorf("expression identifier kind = %v; want variable", kind)
	}
}

func TestAstroTokenizerKeepsFrontmatterState(t *testing.T) {
	tokenize := astroLanguage.Tokenizer.Tokenize
	_, state := tokenize("---", 0, nil)

	tokens, state := tokenize("/* note", state, nil)
	if kind, ok := tokenKindAt(tokens, 0); !ok || kind != editor.TokenComment {
		t.Fatalf("block comment kind = %v; want comment", kind)
	}
	tokens, _ = tokenize("still comment */", state, nil)
	if kind, ok := tokenKindAt(tokens, 0); !ok || kind != editor.TokenComment {
		t.Errorf("continued block comment kind = %v; want comment", kind)
	}
}

func TestAstroTokenizerKeepsExpressionState(t *testing.T) {
	tokenize := astroLanguage.Tokenizer.Tokenize
	_, state := tokenize("<p>{count", 0, nil)
	tokens, _ := tokenize("+ 1}</p>", state, nil)
	if kind, ok := tokenKindAt(tokens, 0); !ok || kind != editor.TokenOperator {
		t.Errorf("continued expression kind = %v; want operator", kind)
	}
}

func TestAstroTokenizerFenceOnlyOpensFrontmatter(t *testing.T) {
	tokenize := astroLanguage.Tokenizer.Tokenize

	_, state := tokenize("<div>hello</div>", 0, nil)
	tokens, state := tokenize("---", state, nil)
	if kind, ok := tokenKindAt(tokens, 0); !ok || kind != editor.TokenText {
		t.Errorf("dashes after markup kind = %v; want text", kind)
	}
	if state&astroFrontmatterState != 0 {
		t.Errorf("dashes after markup entered frontmatter: state %#x", state)
	}
}
