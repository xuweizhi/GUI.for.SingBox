package bridge

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// Associate only with the temporary loopback SOCKS inbound. The UDP socket
// is connected to its relay and never to the destination DNS server.
func udpRelay(ctx context.Context, addr, password string) (net.Conn, net.Conn, error) {
	tcp, err := (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { tcp.Close() })
	defer stop()
	success := false
	defer func() {
		if !success {
			tcp.Close()
		}
	}()
	tcp.SetDeadline(time.Now().Add(2 * time.Second))
	var b [10]byte
	exchange := func(data []byte, n int) bool {
		if _, e := tcp.Write(data); e != nil {
			return false
		}
		_, e := io.ReadFull(tcp, b[:n])
		return e == nil
	}
	auth := append([]byte{1, 5, 'p', 'r', 'o', 'b', 'e', byte(len(password))}, password...)
	if !exchange([]byte{5, 1, 2}, 2) || b[0] != 5 || b[1] != 2 || !exchange(auth, 2) || b[0] != 1 || b[1] != 0 ||
		!exchange([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}, 10) || b[0] != 5 || b[1] != 0 || b[3] != 1 {
		return nil, nil, errors.New("UDP unavailable")
	}
	ip := netip.AddrFrom4([4]byte(b[4:8]))
	port := binary.BigEndian.Uint16(b[8:])
	if !ip.IsLoopback() || port == 0 {
		return nil, nil, errors.New("invalid relay")
	}
	udp, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, port)))
	if err != nil {
		return nil, nil, err
	}
	success = true
	return tcp, udp, nil
}
func validDNSReply(data []byte, id uint16, q dnsmessage.Question) bool {
	var m dnsmessage.Message
	return m.Unpack(data) == nil && m.Response && !m.Truncated && m.ID == id && m.OpCode == 0 && len(m.Questions) == 1 && m.Questions[0] == q && m.RCode == dnsmessage.RCodeSuccess
}
func measureUDP(ctx context.Context, addr, password, target string) (m probeMetric) {
	m = probeMetric{Kind: "udp", State: "unsupported", Reason: "relay"}
	start := time.Now()
	defer func() { m.Elapsed = time.Since(start).Milliseconds() }()
	server, err := netip.ParseAddrPort(target)
	if err != nil || !server.Addr().Is4() {
		return
	}
	tcp, udp, err := udpRelay(ctx, addr, password)
	if err != nil {
		return
	}
	defer tcp.Close()
	defer udp.Close()
	stop := context.AfterFunc(ctx, func() { udp.Close() })
	defer stop()
	header := append([]byte{0, 0, 0, 1}, server.Addr().AsSlice()...)
	header = binary.BigEndian.AppendUint16(header, server.Port())
	question := dnsmessage.Question{Name: dnsmessage.MustNewName("example.com."), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}
	m.State = "failed"
	m.Reason = "timeout"
	for range 3 {
		if ctx.Err() != nil {
			return
		}
		var nonce [2]byte
		rand.Read(nonce[:])
		id := binary.BigEndian.Uint16(nonce[:])
		msg := dnsmessage.Message{Header: dnsmessage.Header{ID: id, RecursionDesired: true}, Questions: []dnsmessage.Question{question}}
		packet, _ := msg.Pack()
		m.Attempts++
		udp.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err = udp.Write(append(header, packet...)); err != nil {
			continue
		}
		buf := make([]byte, 4096)
		for {
			n, err := udp.Read(buf)
			if err != nil {
				break
			}
			if n > len(header) && string(buf[:len(header)]) == string(header) && validDNSReply(buf[len(header):n], id, question) {
				m.Replies++
				m.State = "ok"
				m.Reason = ""
				break
			}
		}
	}
	return
}
