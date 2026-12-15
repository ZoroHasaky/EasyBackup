//go:build !linux && !windows

package restic

import "os/exec"

func setParentDeathSignal(*exec.Cmd) {}

func bindToParent(*exec.Cmd) {}
