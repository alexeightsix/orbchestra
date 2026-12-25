package runtime

import (
	"bytes"
	"encoding/binary"
	"syscall"
	"unsafe"
)

// peerPID is the process at the other end of a socket.
func peerPID(fd int) int {
	const local, peerPID = 0, 2 // SOL_LOCAL, LOCAL_PEERPID
	pid, _ := syscall.GetsockoptInt(fd, local, peerPID)
	return pid
}

// lookUp is what ps would say, without starting it. Only a user's own processes have an argv.
func lookUp(pid int) (p process, ok bool) {
	const pidInfo, shortInfo = 2, 13 // PROC_INFO_CALL_PIDINFO, PROC_PIDT_SHORTBSDINFO
	var info struct {
		PID, Parent, Group, Status uint32
		Name                       [16]byte
		Flags, UID                 uint32
		_                          [6]uint32
	}
	n, _, _ := syscall.Syscall6(syscall.SYS_PROC_INFO, pidInfo, uintptr(pid), shortInfo, 0,
		uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if n != unsafe.Sizeof(info) {
		return p, false
	}
	p = process{parent: int(info.Parent), uid: int(info.UID), name: cString(info.Name[:])}

	name := [3]int32{1, 49, int32(pid)} // CTL_KERN, KERN_PROCARGS2
	data := make([]byte, 16<<10)
	size := uintptr(len(data))
	_, _, errno := syscall.Syscall6(syscall.SYS___SYSCTL, uintptr(unsafe.Pointer(&name)), 3,
		uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(&size)), 0, 0)
	if errno != 0 || size < 4 || size > uintptr(len(data)) {
		return p, true
	}
	count := int(binary.NativeEndian.Uint32(data)) // then the program's path, zeros, and the arguments
	_, rest, _ := bytes.Cut(data[4:size], []byte{0})
	rest = bytes.TrimLeft(rest, "\x00")
	for range min(count, 2) {
		arg, more, whole := bytes.Cut(rest, []byte{0})
		if !whole {
			break
		}
		p.argv, rest = append(p.argv, string(arg)), more
	}
	return p, true
}

func cString(name []byte) string {
	before, _, _ := bytes.Cut(name, []byte{0})
	return string(before)
}
