package format

import "github.com/Licoy/huncrow/internal/settings"

// Preset describes a formatter configuration that users can add to their settings.
type Preset struct {
	ID        string
	Name      string
	Formatter settings.Formatter
	Homepage  string
}

// Presets returns independent copies of the built-in formatter configurations.
func Presets() []Preset {
	return []Preset{
		{
			ID: "prettier", Name: "Prettier", Homepage: "https://prettier.io/",
			Formatter: settings.Formatter{
				Command: []string{"prettier", "--stdin-filepath", "${file}"},
				Languages: []string{
					"javascript", "javascriptreact", "typescript", "typescriptreact",
					"css", "html", "json", "markdown", "yaml", "vue",
				},
				FileTypes: []string{
					".css", ".scss", ".less", ".html", ".htm", ".json", ".jsonc",
					".md", ".markdown", ".mdx", ".yaml", ".yml", ".vue", ".graphql", ".gql",
				},
			},
		},
		{
			ID: "shfmt", Name: "shfmt", Homepage: "https://github.com/mvdan/sh",
			Formatter: settings.Formatter{
				Command:   []string{"shfmt", "--filename", "${file}", "-"},
				Languages: []string{"shellscript"},
				FileTypes: []string{".sh", ".bash", ".bashrc", ".bash_profile"},
			},
		},
		{
			ID: "ruff", Name: "Ruff", Homepage: "https://docs.astral.sh/ruff/",
			Formatter: settings.Formatter{
				Command:   []string{"ruff", "format", "--stdin-filename", "${file}", "-"},
				Languages: []string{"python"},
				FileTypes: []string{".py", ".pyi"},
			},
		},
		{
			ID: "black", Name: "Black", Homepage: "https://black.readthedocs.io/",
			Formatter: settings.Formatter{
				Command:   []string{"black", "--stdin-filename", "${file}", "-"},
				Languages: []string{"python"},
				FileTypes: []string{".py", ".pyi"},
			},
		},
		{
			ID: "clang-format", Name: "clang-format", Homepage: "https://clang.llvm.org/docs/ClangFormat.html",
			Formatter: settings.Formatter{
				Command:   []string{"clang-format", "--assume-filename=${file}"},
				Languages: []string{"c", "cpp", "csharp", "java"},
				FileTypes: []string{".c", ".h", ".cc", ".cpp", ".cxx", ".hpp", ".hh", ".cs", ".java"},
			},
		},
		{
			ID: "stylua", Name: "StyLua", Homepage: "https://github.com/JohnnyMorganz/StyLua",
			Formatter: settings.Formatter{
				Command:   []string{"stylua", "--stdin-filepath", "${file}", "-"},
				Languages: []string{"lua"},
				FileTypes: []string{".lua", ".luau"},
			},
		},
		{
			ID: "taplo", Name: "Taplo", Homepage: "https://taplo.tamasfe.dev/",
			Formatter: settings.Formatter{
				Command:   []string{"taplo", "fmt", "-"},
				Languages: []string{"toml"},
				FileTypes: []string{".toml"},
			},
		},
		{
			ID: "nginx", Name: "nginxfmt", Homepage: "https://github.com/slomkowski/nginx-config-formatter",
			Formatter: settings.Formatter{
				Command:   []string{"nginxfmt", "-"},
				FileTypes: []string{"nginx.conf"},
			},
		},
	}
}
