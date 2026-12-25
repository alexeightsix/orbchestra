package runtime

import (
	"fmt"
	"os"
	"strings"
	"syscall"
)

// peerPID is the process at the other end of a socket.
func peerPID(fd int) int {
	if peer, err := syscall.GetsockoptUcred(fd, syscall.SOL_SOCKET, syscall.SO_PEERCRED); err == nil {
		return int(peer.Pid)
	}
	return 0
}

func lookUp(pid int) (p process, ok bool) {
	status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if err != nil {
		return p, false
	}
	for line := range strings.Lines(string(status)) {
		fmt.Sscanf(line, "Name: %s", &p.name)
		fmt.Sscanf(line, "PPid: %d", &p.parent)
		fmt.Sscanf(line, "Uid: %d", &p.uid)
	}
	line, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if args := strings.Split(string(line), "\x00"); args[0] != "" {
		p.argv = args[:min(2, len(args))]
	}
	return p, true
}
