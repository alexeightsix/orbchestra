package runtime

import (
	"fmt"
	"os"
	"strconv"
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
		switch key, value, _ := strings.Cut(line, ":\t"); key {
		case "Name":
			p.name = strings.TrimSpace(value)
		case "PPid":
			p.parent, _ = strconv.Atoi(strings.TrimSpace(value))
		case "Uid":
			p.uid, _ = strconv.Atoi(strings.Fields(value)[0])
		}
	}
	line, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if args := strings.SplitN(string(line), "\x00", 3); args[0] != "" { // only the first two are used
		p.argv = args[:min(2, len(args))]
	}
	return p, true
}
