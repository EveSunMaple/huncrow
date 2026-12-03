package termsvc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// PrepareZshIntegration adds cwd reporting to a local Zsh session. Pass the
// effective env before blanking inherited variables. The caller owns cleanup
// of the private integration directory after the session closes.
func PrepareZshIntegration(ctx context.Context, env []string) ([]string, func() error, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	dir, err := os.MkdirTemp("", "huncrow-zsh-")
	if err != nil {
		return nil, nil, fmt.Errorf("create Zsh integration directory: %w", err)
	}
	cleanup := func() error { return os.RemoveAll(dir) }
	if err := os.WriteFile(filepath.Join(dir, ".zshenv"), []byte(zshCWDIntegration), 0o600); err != nil {
		return nil, nil, errors.Join(fmt.Errorf("write Zsh integration script: %w", err), cleanup())
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, errors.Join(err, cleanup())
	}

	// A colon prefixes a set value, including an empty one. An empty backup
	// means ZDOTDIR was absent and also overrides an inherited stale backup.
	integrationEnv := make([]string, 0, len(env)+2)
	var original string
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, "ZDOTDIR="); ok {
			original = ":" + value
		} else if !strings.HasPrefix(entry, "HUNCROW_ZDOTDIR=") {
			integrationEnv = append(integrationEnv, entry)
		}
	}
	return append(integrationEnv, "ZDOTDIR="+dir, "HUNCROW_ZDOTDIR="+original), cleanup, nil
}

// MyGo sources this file after restoring the ZDOTDIR it received from Huncrow.
const zshCWDIntegration = `if [[ $HUNCROW_ZDOTDIR == :* ]]; then
  export ZDOTDIR=${HUNCROW_ZDOTDIR#:}
else
  unset ZDOTDIR
fi
unset HUNCROW_ZDOTDIR
[[ ! -r ${ZDOTDIR-$HOME}/.zshenv ]] || source -- "${ZDOTDIR-$HOME}/.zshenv"
[[ -o interactive ]] || return 0

_huncrow_report_cwd() {
  emulate -L zsh
  local LC_ALL=C
  unsetopt multibyte
  local byte escaped encoded=
  local -i i
  for (( i=1; i<=${#PWD}; ++i )); do
    byte=$PWD[i]
    if [[ $byte == [-a-zA-Z0-9._~/] ]]; then
      encoded+=$byte
    else
      builtin printf -v escaped '%%%02X' "'$byte"
      encoded+=$escaped
    fi
  done
  builtin printf '\e]7;file://%s%s\a' "$HOST" "$encoded"
}
autoload -Uz add-zsh-hook
add-zsh-hook chpwd _huncrow_report_cwd
add-zsh-hook precmd _huncrow_report_cwd
_huncrow_report_cwd
`
