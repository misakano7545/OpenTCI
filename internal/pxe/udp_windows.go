//go:build windows

package pxe

import (
	"net"
	"syscall"
)

func enableBroadcast(c *net.UDPConn) error {
	rc, err := c.SyscallConn()
	if err != nil {
		return err
	}
	var serr error
	rc.Control(func(fd uintptr) {
		serr = syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, 0x20, 1)
	})
	return serr
}
