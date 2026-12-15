package restic

import (
	"os/exec"
	"syscall"
)

// setParentDeathSignal 让子进程在 easybackup 意外退出时被内核结束，不会残留下来继续占着仓库锁。
func setParentDeathSignal(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}

func bindToParent(*exec.Cmd) {}
