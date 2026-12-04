package settings

import (
	"fmt"
	"strconv"
	"testing"
)

func TestLoadGitAutoFetchPeriodBounds(t *testing.T) {
	for _, seconds := range []int{60, MaxGitAutoFetchPeriod} {
		t.Run(strconv.Itoa(seconds), func(t *testing.T) {
			path := writeSettings(t, fmt.Sprintf(`{"git.autofetchPeriod": %d}`, seconds))
			want := Defaults()
			want.GitAutoFetchPeriod = seconds
			assertLoadedSettings(t, path, want, nil)
		})
	}
}

func TestLoadGitRepositoryScanMaxDepthBounds(t *testing.T) {
	for _, depth := range []int{-1, 0, 8} {
		t.Run(strconv.Itoa(depth), func(t *testing.T) {
			path := writeSettings(t, fmt.Sprintf(`{"git.repositoryScanMaxDepth": %d}`, depth))
			want := Defaults()
			want.GitRepositoryScanMaxDepth = depth
			assertLoadedSettings(t, path, want, nil)
		})
	}
}

func TestLoadGitSubmoduleUpdateModes(t *testing.T) {
	for _, mode := range []string{"prompt", "always", "never"} {
		t.Run(mode, func(t *testing.T) {
			path := writeSettings(t, fmt.Sprintf(`{"git.submoduleUpdate": %q}`, mode))
			want := Defaults()
			want.GitSubmoduleUpdate = mode
			assertLoadedSettings(t, path, want, nil)
		})
	}
}

func TestLoadInvalidGitSettings(t *testing.T) {
	for _, tc := range []struct {
		key, valid string
		invalid    []string
	}{
		{"git.autofetchPeriod", `60`, []string{`59`, `60.5`, `"180"`, `null`, strconv.FormatInt(int64(MaxGitAutoFetchPeriod)+1, 10)}},
		{"git.repositoryScanMaxDepth", `0`, []string{`-2`, `9`, `1.5`, `"1"`, `null`}},
		{"git.detectSubmodules", `false`, []string{`"false"`, `null`}},
		{"git.ignoredRepositories", `["repo"]`, []string{`{}`, `null`, `["repo", null]`, `["repo", 1]`}},
		{"git.updateMethod", `"rebase"`, []string{`"ff-only"`, `true`, `null`}},
		{"git.syncBranchOperations", `false`, []string{`"false"`, `null`}},
		{"git.submoduleUpdate", `"never"`, []string{`"invalid"`, `true`, `null`}},
		{"git.autoStash", `false`, []string{`"false"`}},
		{"git.confirmForcePush", `false`, []string{`"false"`}},
		{"git.signoff", `true`, []string{`"true"`}},
		{"git.commitSign", `true`, []string{`"true"`}},
		{"git.blameInline", `false`, []string{`"false"`}},
		{"git.stageCheckboxes", `true`, []string{`"true"`}},
		{"git.hostingKind", `{"git.example":"gitlab"}`, []string{
			`{"git.example":"unknown"}`, `{"git.example":42}`, `{"git.example":null}`,
			`{"":"gitlab"}`, `{"https://git.example":"gitlab"}`, `{"git.example/path":"gitlab"}`,
		}},
	} {
		for _, invalid := range tc.invalid {
			t.Run(tc.key+"/"+invalid, func(t *testing.T) {
				source := fmt.Sprintf(`{%q: %s, %q: %s}`, tc.key, tc.valid, tc.key, invalid)
				assertLoadedSettings(t, writeSettings(t, source), Defaults(), []string{tc.key})
			})
		}
	}
}

func TestSaveGitSettingsRoundTrip(t *testing.T) {
	path := writeSettings(t, `// Git settings
{
  "git.hostingKind": {
    "forge.example:8443": "gitlab", // keep host note
    "retired.example": "gitea",
  },
  "future.option" : [1, 2,], // keep unrelated comment
}
`)
	current := Defaults()
	current.GitHostingKind["forge.example:8443"] = "gitlab"
	current.GitHostingKind["retired.example"] = "gitea"
	assertLoadedSettings(t, path, current, []string{"future.option"})

	current.GitAutoFetchPeriod = 600
	current.GitRepositoryScanMaxDepth = -1
	current.GitDetectSubmodules = false
	current.GitIgnoredRepositories = []string{"nested/repo", "/path/repo", "nested/repo"}
	current.GitUpdateMethod = "ffOnly"
	current.GitSyncBranchOperations = false
	current.GitSubmoduleUpdate = "always"
	current.GitAutoStash = false
	current.GitConfirmForcePush = false
	current.GitSignoff = true
	current.GitCommitSign = true
	current.GitBlameInline = false
	current.GitStageCheckboxes = true
	current.GitHostingKind = map[string]string{
		"forge.example:8443": "gitea",
		"[::1]:8443":         "gitlab",
		"azure.example":      "azure",
		"bitbucket.example":  "bitbucket",
		"gitee.example":      "gitee",
		"github.example":     "github",
	}
	const updated = `// Git settings
{
  "git.hostingKind": {
    "forge.example:8443": "gitea", // keep host note
    "[::1]:8443": "gitlab",
    "azure.example": "azure",
    "bitbucket.example": "bitbucket",
    "gitee.example": "gitee",
    "github.example": "github",
  },
  "future.option" : [1, 2,], // keep unrelated comment
  "git.autofetchPeriod": 600,
  "git.repositoryScanMaxDepth": -1,
  "git.detectSubmodules": false,
  "git.ignoredRepositories": ["nested/repo","/path/repo","nested/repo"],
  "git.updateMethod": "ffOnly",
  "git.syncBranchOperations": false,
  "git.submoduleUpdate": "always",
  "git.autoStash": false,
  "git.confirmForcePush": false,
  "git.signoff": true,
  "git.commitSign": true,
  "git.blameInline": false,
  "git.stageCheckboxes": true,
}
`
	saveAndCheck(t, path, current, updated)
	assertLoadedSettings(t, path, current, []string{"future.option"})
	saveAndCheck(t, path, current, updated)
}
