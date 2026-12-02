//go:build !windows

package wsl

import "os/exec"

func configureProcess(*exec.Cmd) {}
