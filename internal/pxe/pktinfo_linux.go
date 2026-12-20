//go:build linux

package pxe

import (
	"net"
	"syscall"
	"unsafe"
)

// enablePktInfo makes the kernel report the receiving interface (IP_PKTINFO)
// so replies can be sent back out of the same interface.
func enablePktInfo(c *net.UDPConn) error {
	rc, err := c.SyscallConn()
	if err != nil {
		return err
	}
	var serr error
	if err := rc.Control(func(fd uintptr) {
		serr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_PKTINFO, 1)
	}); err != nil {
		return err
	}
	return serr
}

func readPacket(c *net.UDPConn, buf []byte) (int, *net.UDPAddr, int, error) {
	oob := make([]byte, 128)
	n, oobn, _, from, err := c.ReadMsgUDP(buf, oob)
	idx := 0
	if oobn > 0 {
		if msgs, perr := syscall.ParseSocketControlMessage(oob[:oobn]); perr == nil {
			for _, m := range msgs {
				if m.Header.Level == syscall.IPPROTO_IP && m.Header.Type == syscall.IP_PKTINFO &&
					len(m.Data) >= int(unsafe.Sizeof(syscall.Inet4Pktinfo{})) {
					pi := (*syscall.Inet4Pktinfo)(unsafe.Pointer(&m.Data[0]))
					idx = int(pi.Ifindex)
				}
			}
		}
	}
	return n, from, idx, err
}

func writePacket(c *net.UDPConn, b []byte, to *net.UDPAddr, ifindex int) error {
	if ifindex <= 0 {
		_, _, err := c.WriteMsgUDP(b, nil, to)
		return err
	}
	oob := make([]byte, syscall.CmsgSpace(syscall.SizeofInet4Pktinfo))
	hdr := (*syscall.Cmsghdr)(unsafe.Pointer(&oob[0]))
	hdr.Level = syscall.IPPROTO_IP
	hdr.Type = syscall.IP_PKTINFO
	hdr.SetLen(syscall.CmsgLen(syscall.SizeofInet4Pktinfo))
	pi := syscall.Inet4Pktinfo{Ifindex: int32(ifindex)}
	copy(oob[syscall.CmsgLen(0):], unsafe.Slice((*byte)(unsafe.Pointer(&pi)), int(unsafe.Sizeof(pi))))
	_, _, err := c.WriteMsgUDP(b, oob, to)
	return err
}
