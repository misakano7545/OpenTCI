//go:build !linux

package pxe

import "net"

func enablePktInfo(c *net.UDPConn) error { return nil }

func readPacket(c *net.UDPConn, buf []byte) (int, *net.UDPAddr, int, error) {
	n, from, err := c.ReadFromUDP(buf)
	return n, from, 0, err
}

func writePacket(c *net.UDPConn, b []byte, to *net.UDPAddr, ifindex int) error {
	_, err := c.WriteToUDP(b, to)
	return err
}
