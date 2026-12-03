package app

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui/editor"
)

func TestLanguageForCMake(t *testing.T) {
	want := cmakeLanguage()
	if want == nil || want.Name != "CMake" {
		t.Fatalf("cmakeLanguage() = %v, want CMake", want)
	}

	for _, path := range []string{
		"CMakeLists.txt",
		"cmakelists.txt",
		"CMAKELISTS.TXT",
		"sub/CMakeLists.txt",
		`C:\proj\CMakeLists.txt`,
		"FindFoo.cmake",
		"MODULE.CMAKE",
		"cmake/Modules/Setup.cmake",
	} {
		if got := languageFor(path); got != want {
			t.Errorf("languageFor(%q) = %p (%v), want %p", path, got, got, want)
		}
		if got := languageForText(path, "#!/usr/bin/env python3\n"); got != want {
			t.Errorf("languageForText(%q) = %p (%v), want %p", path, got, got, want)
		}
	}

	for _, path := range []string{"CMakeLists.txt.bak", "dir.cmake/notes.txt", "README.txt", ""} {
		if got := languageFor(path); got != nil {
			t.Errorf("languageFor(%q) = %v, want nil", path, got)
		}
	}

	if want.LineComment != "#" {
		t.Errorf("LineComment = %q, want #", want.LineComment)
	}
	if len(want.Brackets) != 1 || want.Brackets[0].Open != "(" || want.Brackets[0].Close != ")" {
		t.Errorf("Brackets = %+v, want [()]", want.Brackets)
	}
	if len(want.AutoClose) != 2 || want.AutoClose[0].Open != "(" || want.AutoClose[1].Open != `"` {
		t.Errorf("AutoClose = %+v, want () and \"\"", want.AutoClose)
	}
	if want.TabSize != 2 {
		t.Errorf("TabSize = %d, want 2", want.TabSize)
	}

	w := New(Options{})
	t.Cleanup(w.shutdown)
	tab := makeEditorTab(1, "/tmp/notes.txt", "project(Demo)\n")
	entries := w.statusLanguageMenuEntries(tab)
	idx := slices.IndexFunc(entries, func(e menuEntry) bool { return e.Label == "CMake" })
	if idx < 0 || entries[idx].Do == nil {
		t.Fatal("statusLanguageMenuEntries missing clickable CMake entry")
	}
	entries[idx].Do()
	if got := tab.st.Buffer.Language(); got != want {
		t.Errorf("after choosing CMake, language = %v, want CMake", got)
	}
}

func assertTokenCoversLine(t *testing.T, line string, toks []editor.Token) {
	t.Helper()
	if line == "" {
		if len(toks) != 0 {
			t.Fatalf("empty line produced tokens %+v", toks)
		}
		return
	}
	prev := 0
	for _, tk := range toks {
		if tk.End <= prev || tk.End > len(line) {
			t.Fatalf("line %q invalid token boundary %+v after %d", line, tk, prev)
		}
		prev = tk.End
	}
	if prev != len(line) {
		t.Fatalf("line %q tokens end at %d, want %d", line, prev, len(line))
	}
}

func TestCMakeTokenizerCommentsAndBracketArgs(t *testing.T) {
	tok := cmakeLanguage().Tokenizer

	t.Run("line comments and inline bracket comment", func(t *testing.T) {
		line := "set(A #[[ inline ]] 1) # trailing"
		toks, state := tok.Tokenize(line, 0, nil)
		assertTokenCoversLine(t, line, toks)
		if state != 0 {
			t.Fatalf("state = %d, want 0", state)
		}
		if kind, ok := findTokenKind(line, toks, "#[[ inline ]]"); !ok || kind != editor.TokenComment {
			t.Errorf("inline bracket comment kind = (%v, %v), want TokenComment", kind, ok)
		}
		if kind, ok := findTokenKind(line, toks, "1"); !ok || kind != editor.TokenNumber {
			t.Errorf("number 1 kind = (%v, %v), want TokenNumber", kind, ok)
		}
		if kind, ok := findTokenKind(line, toks, "# trailing"); !ok || kind != editor.TokenComment {
			t.Errorf("trailing comment kind = (%v, %v), want TokenComment", kind, ok)
		}
	})

	t.Run("multiline bracket comment matches equal count", func(t *testing.T) {
		lines := []string{
			"  #[==[ start comment",
			"still comment ]] and ]=] and set(X 1)",
			"",
			"done ]==] set(AFTER 2)",
		}
		var state uint64
		for i, line := range lines {
			var toks []editor.Token
			toks, state = tok.Tokenize(line, state, nil)
			assertTokenCoversLine(t, line, toks)
			switch i {
			case 0:
				if state == 0 {
					t.Fatalf("line 0 state = 0, want open bracket comment state")
				}
				if kind, ok := tokenKindAt(toks, strings.Index(line, "#[==")); !ok || kind != editor.TokenComment {
					t.Errorf("line 0 comment kind = (%v, %v), want TokenComment", kind, ok)
				}
			case 1:
				if state == 0 {
					t.Fatalf("line 1 closed bracket comment on mismatched ]] / ]=]")
				}
				if kind, ok := tokenKindAt(toks, strings.Index(line, "set")); !ok || kind != editor.TokenComment {
					t.Errorf("line 1 set kind = (%v, %v), want TokenComment", kind, ok)
				}
			case 2:
				if state == 0 {
					t.Fatalf("empty line lost bracket comment state")
				}
			case 3:
				if state != 0 {
					t.Fatalf("line 3 state = %d, want 0 after ]==]", state)
				}
				if kind, ok := tokenKindAt(toks, strings.Index(line, "done")); !ok || kind != editor.TokenComment {
					t.Errorf("line 3 done kind = (%v, %v), want TokenComment", kind, ok)
				}
				if kind, ok := findTokenKind(line, toks, "2"); !ok || kind != editor.TokenNumber {
					t.Errorf("line 3 number after comment kind = (%v, %v), want TokenNumber", kind, ok)
				}
			}
		}
	})

	t.Run("multiline bracket arguments ignore interpolation and mismatched closers", func(t *testing.T) {
		lines := []string{
			"set(DOC [=[line 1",
			"literal ]] ${NOT_VAR} # not comment",
			"]=])",
		}
		var state uint64
		for i, line := range lines {
			var toks []editor.Token
			toks, state = tok.Tokenize(line, state, nil)
			assertTokenCoversLine(t, line, toks)
			switch i {
			case 0:
				if state == 0 {
					t.Fatal("line 0 expected open bracket arg state")
				}
				if kind, ok := findTokenKind(line, toks, "set"); !ok || kind != editor.TokenFunction {
					t.Errorf("set kind = (%v, %v), want TokenFunction", kind, ok)
				}
				if kind, ok := tokenKindAt(toks, strings.Index(line, "[=[")); !ok || kind != editor.TokenString {
					t.Errorf("[=[ kind = (%v, %v), want TokenString", kind, ok)
				}
			case 1:
				if state == 0 {
					t.Fatal("line 1 closed [=[ early on ]]")
				}
				for _, probe := range []string{"${NOT_VAR}", "# not comment"} {
					if kind, ok := tokenKindAt(toks, strings.Index(line, probe)); !ok || kind != editor.TokenString {
						t.Errorf("line 1 %q kind = (%v, %v), want TokenString", probe, kind, ok)
					}
				}
			case 2:
				if state != 0 {
					t.Fatalf("line 2 state = %d, want 0", state)
				}
				if kind, ok := findTokenKind(line, toks, "]=]"); !ok || kind != editor.TokenString {
					t.Errorf("line 2 ]=] kind = (%v, %v), want TokenString", kind, ok)
				}
				if kind, ok := findTokenKind(line, toks, ")"); !ok || kind != editor.TokenPunctuation {
					t.Errorf("line 2 ) kind = (%v, %v), want TokenPunctuation", kind, ok)
				}
			}
		}
	})

	t.Run("plain bracket arg [[ ... ]]", func(t *testing.T) {
		lines := []string{"message([[a", "b]])"}
		var state uint64
		var toks []editor.Token
		toks, state = tok.Tokenize(lines[0], state, nil)
		assertTokenCoversLine(t, lines[0], toks)
		if state == 0 {
			t.Fatal("expected open [[ state")
		}
		toks, state = tok.Tokenize(lines[1], state, nil)
		assertTokenCoversLine(t, lines[1], toks)
		if state != 0 {
			t.Fatalf("state = %d, want 0", state)
		}
		if kind, ok := findTokenKind(lines[1], toks, "b]]"); !ok || kind != editor.TokenString {
			t.Errorf("b]] kind = (%v, %v), want TokenString", kind, ok)
		}
	})
}

func TestCMakeTokenizerStringsVarsAndGenExpr(t *testing.T) {
	tok := cmakeLanguage().Tokenizer

	t.Run("quoted string escapes and variables across lines", func(t *testing.T) {
		lines := []string{
			`message(STATUS "hi \"${ESC}\" ${PROJECT_NAME}`,
			`env=$ENV{PATH} cache=$CACHE{BUILD_TYPE} \${LIT}")`,
		}
		var state uint64
		toks0, state := tok.Tokenize(lines[0], state, nil)
		assertTokenCoversLine(t, lines[0], toks0)
		if state == 0 {
			t.Fatal("line 0 expected open quoted string state")
		}
		if kind, ok := findTokenKind(lines[0], toks0, `\"`); !ok || kind != editor.TokenEscape {
			t.Errorf("escaped quote kind = (%v, %v), want TokenEscape", kind, ok)
		}
		if kind, ok := findTokenKind(lines[0], toks0, "${PROJECT_NAME}"); !ok || kind != editor.TokenVariable {
			t.Errorf("${PROJECT_NAME} in string kind = (%v, %v), want TokenVariable", kind, ok)
		}

		toks1, state := tok.Tokenize(lines[1], state, nil)
		assertTokenCoversLine(t, lines[1], toks1)
		if state != 0 {
			t.Fatalf("line 1 state = %d, want 0", state)
		}
		if kind, ok := findTokenKind(lines[1], toks1, "$ENV{PATH}"); !ok || kind != editor.TokenVariable {
			t.Errorf("$ENV{PATH} in string kind = (%v, %v), want TokenVariable", kind, ok)
		}
		if kind, ok := findTokenKind(lines[1], toks1, "$CACHE{BUILD_TYPE}"); !ok || kind != editor.TokenVariable {
			t.Errorf("$CACHE{BUILD_TYPE} in string kind = (%v, %v), want TokenVariable", kind, ok)
		}
		if kind, ok := findTokenKind(lines[1], toks1, `\$`); !ok || kind != editor.TokenEscape {
			t.Errorf(`escaped \$ kind = (%v, %v), want TokenEscape`, kind, ok)
		}
		if kind, ok := tokenKindAt(toks1, strings.Index(lines[1], "{LIT}")); !ok || kind != editor.TokenString {
			t.Errorf("{LIT} after escaped dollar kind = (%v, %v), want TokenString", kind, ok)
		}
	})

	t.Run("unquoted variable references and nested braces", func(t *testing.T) {
		line := "set(OUT ${A_${B}} $ENV{HOME} $CACHE{CC})"
		toks, state := tok.Tokenize(line, 0, nil)
		assertTokenCoversLine(t, line, toks)
		if state != 0 {
			t.Fatalf("state = %d, want 0", state)
		}
		for _, v := range []string{"${A_${B}}", "$ENV{HOME}", "$CACHE{CC}"} {
			if kind, ok := findTokenKind(line, toks, v); !ok || kind != editor.TokenVariable {
				t.Errorf("%q kind = (%v, %v), want TokenVariable", v, kind, ok)
			}
		}
	})

	t.Run("generator expressions outside and inside strings", func(t *testing.T) {
		line := `target_compile_definitions(app PRIVATE $<$<CONFIG:Debug>:DBG> "$<BUILD_INTERFACE:${CMAKE_SOURCE_DIR}/inc>")`
		toks, state := tok.Tokenize(line, 0, nil)
		assertTokenCoversLine(t, line, toks)
		if state != 0 {
			t.Fatalf("state = %d, want 0", state)
		}
		if kind, ok := findTokenKind(line, toks, "$<$<CONFIG:Debug>:DBG>"); !ok || kind != editor.TokenType {
			t.Errorf("nested genex kind = (%v, %v), want TokenType", kind, ok)
		}
		if kind, ok := findTokenKind(line, toks, "$<BUILD_INTERFACE:"); !ok || kind != editor.TokenType {
			t.Errorf("genex prefix in string kind = (%v, %v), want TokenType", kind, ok)
		}
		if kind, ok := findTokenKind(line, toks, "${CMAKE_SOURCE_DIR}"); !ok || kind != editor.TokenVariable {
			t.Errorf("var inside genex in string kind = (%v, %v), want TokenVariable", kind, ok)
		}
		if kind, ok := findTokenKind(line, toks, "/inc>"); !ok || kind != editor.TokenType {
			t.Errorf("genex suffix in string kind = (%v, %v), want TokenType", kind, ok)
		}
	})
}

func TestCMakeTokenizerCommandsKeywordsConstantsAndNumbers(t *testing.T) {
	tok := cmakeLanguage().Tokenizer

	t.Run("commands and control flow case insensitivity", func(t *testing.T) {
		cases := []struct {
			line string
			word string
			want editor.TokenKind
		}{
			{"cmake_minimum_required(VERSION 3.20)", "cmake_minimum_required", editor.TokenFunction},
			{"  add_executable (app main.cpp)", "add_executable", editor.TokenFunction},
			{"set(X inner_call(1))", "inner_call", editor.TokenVariable},
			{"if(WIN32)", "if", editor.TokenKeyword},
			{"  IF(APPLE)", "IF", editor.TokenKeyword},
			{"  ElseIf(UNIX)", "ElseIf", editor.TokenKeyword},
			{"  ELSE()", "ELSE", editor.TokenKeyword},
			{"EndIf()", "EndIf", editor.TokenKeyword},
			{"foreach(X IN LISTS Y)", "foreach", editor.TokenKeyword},
			{"EndForEach()", "EndForEach", editor.TokenKeyword},
			{"WHILE(COND)", "WHILE", editor.TokenKeyword},
			{"endwhile()", "endwhile", editor.TokenKeyword},
			{"Function(my_fn)", "Function", editor.TokenKeyword},
			{"endfunction()", "endfunction", editor.TokenKeyword},
			{"MACRO(my_mac)", "MACRO", editor.TokenKeyword},
			{"endmacro()", "endmacro", editor.TokenKeyword},
			{"  RETURN()", "RETURN", editor.TokenKeyword},
			{"  Break()", "Break", editor.TokenKeyword},
			{"  Continue()", "Continue", editor.TokenKeyword},
			{"  Block()", "Block", editor.TokenKeyword},
			{"  EndBlock()", "EndBlock", editor.TokenKeyword},
		}
		for _, tc := range cases {
			toks, _ := tok.Tokenize(tc.line, 0, nil)
			assertTokenCoversLine(t, tc.line, toks)
			if got, ok := findTokenKind(tc.line, toks, tc.word); !ok || got != tc.want {
				t.Errorf("%q: %q kind = (%v, %v), want %v", tc.line, tc.word, got, ok, tc.want)
			}
		}
	})

	t.Run("constants uppercase only and keyword arguments", func(t *testing.T) {
		consts := "set(FLAGS ON OFF TRUE FALSE YES NO Y N IGNORE NOTFOUND)"
		toks, _ := tok.Tokenize(consts, 0, nil)
		assertTokenCoversLine(t, consts, toks)
		for _, c := range []string{"ON", "OFF", "TRUE", "FALSE", "YES", "NO", "Y", "N", "IGNORE", "NOTFOUND"} {
			if got, ok := findTokenKind(consts, toks, c); !ok || got != editor.TokenConstant {
				t.Errorf("constant %q kind = (%v, %v), want TokenConstant", c, got, ok)
			}
		}

		lower := "set(FLAGS on off true false yes no y n ignore notfound public private)"
		ltoks, _ := tok.Tokenize(lower, 0, nil)
		for _, w := range []string{"on", "off", "true", "false", "yes", "no", "y", "n", "ignore", "notfound", "public", "private"} {
			if got, ok := findTokenKind(lower, ltoks, w); !ok || got != editor.TokenVariable {
				t.Errorf("lowercase %q kind = (%v, %v), want TokenVariable", w, got, ok)
			}
		}

		kwArgs := "target_link_libraries(app PUBLIC PRIVATE INTERFACE REQUIRED COMPONENTS STATIC SHARED MODULE OBJECT IMPORTED ALIAS VERSION LANGUAGES CACHE PARENT_SCOPE FORCE NAME COMMAND DEPENDS OUTPUT TARGET DESTINATION AND OR NOT STREQUAL EQUAL LESS GREATER MATCHES DEFINED EXISTS)"
		ktoks, _ := tok.Tokenize(kwArgs, 0, nil)
		assertTokenCoversLine(t, kwArgs, ktoks)
		for _, kw := range []string{
			"PUBLIC", "PRIVATE", "INTERFACE", "REQUIRED", "COMPONENTS",
			"STATIC", "SHARED", "MODULE", "OBJECT", "IMPORTED", "ALIAS",
			"VERSION", "LANGUAGES", "CACHE", "PARENT_SCOPE", "FORCE",
			"NAME", "COMMAND", "DEPENDS", "OUTPUT", "TARGET", "DESTINATION",
			"AND", "OR", "NOT", "STREQUAL", "EQUAL", "LESS", "GREATER",
			"MATCHES", "DEFINED", "EXISTS",
		} {
			if got, ok := findTokenKind(kwArgs, ktoks, kw); !ok || got != editor.TokenKeyword {
				t.Errorf("keyword arg %q kind = (%v, %v), want TokenKeyword", kw, got, ok)
			}
		}
	})

	t.Run("numbers and path boundary safety", func(t *testing.T) {
		line := "cmake_minimum_required(VERSION 3.20.1 42 0x10)"
		toks, _ := tok.Tokenize(line, 0, nil)
		assertTokenCoversLine(t, line, toks)
		for _, num := range []string{"3.20.1", "42", "0x10"} {
			if got, ok := findTokenKind(line, toks, num); !ok || got != editor.TokenNumber {
				t.Errorf("number %q kind = (%v, %v), want TokenNumber", num, got, ok)
			}
		}

		paths := "add_executable(app src/if.cpp 3rdparty/foo.c my-PUBLIC-lib)"
		ptoks, _ := tok.Tokenize(paths, 0, nil)
		assertTokenCoversLine(t, paths, ptoks)
		for _, tk := range ptoks {
			if tk.Kind == editor.TokenKeyword || tk.Kind == editor.TokenNumber || tk.Kind == editor.TokenConstant {
				t.Errorf("unexpected highlight token %+v in %q", tk, paths)
			}
		}
	})

	t.Run("preserves existing dst tokens", func(t *testing.T) {
		pre := []editor.Token{{End: 0, Kind: editor.TokenComment}}
		appended, _ := tok.Tokenize("project(App)", 0, pre)
		if len(appended) < 2 || appended[0] != (editor.Token{End: 0, Kind: editor.TokenComment}) {
			t.Fatalf("existing prefix token mutated: %+v", appended)
		}
	})
}
