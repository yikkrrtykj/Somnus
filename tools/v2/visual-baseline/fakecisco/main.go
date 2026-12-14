// Command fakecisco is RC.3 visual-baseline test equipment (Issue #191): a
// simulated Cisco IOS DHCP server reachable over Telnet and SSH on the
// loopback, answering the read-only commands the monitor's Cisco DHCP
// source sends with the sanitized V1 C3850 recordings
// (librenms+grafana/tests/fixtures/c3850_dhcp_*_sanitized.txt).
//
// It is never part of the product or the release: the visual baseline
// starts it next to the real binary so the Diagnostics DHCP panel can be
// photographed on the real Telnet/SSH protocol path. Credentials are fixed
// test values (admin / vb-pw, enable vb-en).
package main

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
)

const (
	user     = "admin"
	password = "vb-pw"
	enable   = "vb-en"
	hostname = "C3850-CORE"
)

func main() {
	telnetAddr := flag.String("telnet", "127.0.0.1:18293", "Telnet listen address (empty: off)")
	sshAddr := flag.String("ssh", "127.0.0.1:18294", "SSH listen address (empty: off)")
	fixtures := flag.String("fixtures", "librenms+grafana/tests/fixtures", "directory of the sanitized C3850 recordings")
	hostKeyOut := flag.String("hostkey-out", "", "write the SSH host key (authorized_keys line) to this file")
	flag.Parse()

	outputs, err := loadOutputs(*fixtures)
	if err != nil {
		log.Fatal(err)
	}
	if *telnetAddr != "" {
		ln, err := net.Listen("tcp", *telnetAddr)
		if err != nil {
			log.Fatal(err)
		}
		go acceptLoop(ln, func(c net.Conn) { serveTelnet(c, outputs) })
	}
	if *sshAddr != "" {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			log.Fatal(err)
		}
		signer, err := ssh.NewSignerFromKey(priv)
		if err != nil {
			log.Fatal(err)
		}
		if *hostKeyOut != "" {
			line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
			if err := os.WriteFile(*hostKeyOut, []byte(line+"\n"), 0o600); err != nil {
				log.Fatal(err)
			}
		}
		ln, err := net.Listen("tcp", *sshAddr)
		if err != nil {
			log.Fatal(err)
		}
		go acceptLoop(ln, func(c net.Conn) { serveSSH(c, signer, outputs) })
	}
	fmt.Println("fakecisco ready")
	select {}
}

func acceptLoop(ln net.Listener, serve func(net.Conn)) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go serve(c)
	}
}

// section returns the output of one command in a recorded session.
func section(all, cmd string) string {
	i := strings.Index(all, "#"+cmd)
	if i < 0 {
		return ""
	}
	rest := all[i+len(cmd)+1:]
	if j := strings.Index(rest, hostname+"#"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

func loadOutputs(dir string) (map[string]string, error) {
	pool, err := os.ReadFile(filepath.Join(dir, "c3850_dhcp_pool_sanitized.txt"))
	if err != nil {
		return nil, err
	}
	aux, err := os.ReadFile(filepath.Join(dir, "c3850_dhcp_aux_sanitized.txt"))
	if err != nil {
		return nil, err
	}
	var bind, arp strings.Builder
	bind.WriteString("Bindings from all pools not associated with VRF:\nIP address      Client-ID/              Lease expiration        Type       State      Interface\n                Hardware address/\n                User name\n")
	arp.WriteString("Protocol  Address          Age (min)  Hardware Addr   Type   Interface\n")
	for i := 11; i <= 76; i++ {
		bind.WriteString("198.18.0." + strconv.Itoa(i) + "     01aa.bbcc.00" + fmt.Sprintf("%02x.%02x", i/256, i%256) + "       Dec 14 2026 10:00 AM    Automatic  Active     Vlan10\n")
	}
	// A text client identifier (wrapped, as IOS prints it): never a MAC.
	bind.WriteString("198.18.0.77     0063.6973.636f.2d30.    Infinite                Manual     Active     Unknown\n                3030.632e.3239.6431.\n                3130\n")
	arp.WriteString("Internet  198.18.0.1               -   00a3.d1ee.0041  ARPA   Vlan10\n")
	for i := 11; i <= 20; i++ {
		arp.WriteString("Internet  198.18.0." + strconv.Itoa(i) + "        2   aabb.cc00." + fmt.Sprintf("%04x", i) + "  ARPA   Vlan10\n")
	}
	for i := 150; i <= 152; i++ {
		arp.WriteString("Internet  198.18.0." + strconv.Itoa(i) + "        3   aabb.cc00." + fmt.Sprintf("%04x", i) + "  ARPA   Vlan10\n")
	}
	return map[string]string{
		"terminal length 0":              "",
		"terminal width 0":               "",
		"show privilege":                 "Current privilege level is 15",
		"show ip dhcp pool":              section(string(pool), "show ip dhcp pool"),
		"show ip dhcp conflict":          "IP address        Detection method   Detection time          VRF\n198.18.0.77       Ping               Dec 13 2026 09:40 AM\n",
		"show ip dhcp server statistics": section(string(aux), "show ip dhcp server statistics"),
		"show running-config | include ^ip dhcp excluded-address": section(string(aux), "show running-config | include ^ip dhcp excluded-address"),
		// Synthetic (no V1 capture of this command): SVIs of the sanitized
		// pools, a routed port with an address of its own, an SVI without.
		"show running-config | include ^interface |^ ip address": "interface Vlan1\n no ip address\ninterface Vlan10\n ip address 198.18.0.1 255.255.255.0\ninterface Vlan20\n ip address 198.18.1.1 255.255.255.0\ninterface GigabitEthernet1/0/48\n ip address 198.18.2.1 255.255.255.0\n",
		"show ip dhcp binding": bind.String(),
		"show ip arp":          arp.String(),
	}, nil
}

// faultOf reads a fault mode from the Telnet login name (RC.4 R02 visual
// evidence): "admin" is the normal switch; "admin+<mode>" the same switch
// with one fault: noexcl (the exclusion command is not supported),
// noconflict (the conflict command is not supported), arpfail (the session
// drops on the ARP read) or partial (the first pool omits its leased count).
func faultOf(login string) (string, bool) {
	name, mode, _ := strings.Cut(login, "+")
	if name != user {
		return "", false
	}
	switch mode {
	case "", "noexcl", "noconflict", "arpfail", "partial":
		return mode, true
	}
	return "", false
}

// withFault returns the outputs of one fault mode (a copy).
func withFault(outputs map[string]string, mode string) map[string]string {
	out := make(map[string]string, len(outputs))
	for k, v := range outputs {
		out[k] = v
	}
	switch mode {
	case "noexcl":
		delete(out, "show running-config | include ^ip dhcp excluded-address")
	case "noconflict":
		delete(out, "show ip dhcp conflict")
	case "partial":
		var b strings.Builder
		dropped := false
		for _, l := range strings.SplitAfter(out["show ip dhcp pool"], "\n") {
			if !dropped && strings.Contains(l, "Leased addresses") {
				dropped = true
				continue
			}
			b.WriteString(l)
		}
		out["show ip dhcp pool"] = b.String()
	}
	return out
}

func reply(outputs map[string]string, cmd string) string {
	if out, ok := outputs[cmd]; ok {
		return out
	}
	return "                 ^\n% Invalid input detected at '^' marker.\n"
}

// Telnet option bytes.
const (
	tIAC  = 255
	tDONT = 254
	tDO   = 253
	tWONT = 252
	tWILL = 251
	tSB   = 250
	tSE   = 240
)

func serveTelnet(c net.Conn, outputs map[string]string) {
	defer c.Close()
	r := bufio.NewReader(c)
	_, _ = c.Write([]byte{tIAC, tWILL, 1, tIAC, tWILL, 3, tIAC, tDO, 31})
	_, _ = c.Write([]byte("\r\n\r\nUser Access Verification\r\n\r\nUsername: "))
	line := func() (string, bool) {
		var b []byte
		for {
			x, err := r.ReadByte()
			if err != nil {
				return "", false
			}
			if x == tIAC {
				cmd, _ := r.ReadByte()
				if cmd == tSB {
					for {
						y, err := r.ReadByte()
						if err != nil {
							return "", false
						}
						if y == tSE {
							break
						}
					}
					continue
				}
				_, _ = r.ReadByte()
				continue
			}
			if x == '\n' {
				return strings.TrimRight(string(b), "\r\x00"), true
			}
			if x != 0 {
				b = append(b, x)
			}
		}
	}
	u, ok := line()
	mode, faulty := faultOf(u)
	if !ok || !faulty {
		_, _ = c.Write([]byte("\r\n% Login invalid\r\n"))
		return
	}
	outputs = withFault(outputs, mode)
	_, _ = c.Write([]byte("Password: "))
	if p, ok := line(); !ok || p != password {
		_, _ = c.Write([]byte("\r\n% Authentication failed\r\n"))
		return
	}
	prompt := hostname + ">"
	_, _ = c.Write([]byte("\r\n" + prompt))
	for {
		cmd, ok := line()
		if !ok || cmd == "exit" {
			return
		}
		cmd = strings.TrimSpace(cmd)
		if cmd == "" {
			_, _ = c.Write([]byte("\r\n" + prompt))
			continue
		}
		if cmd == "enable" {
			_, _ = c.Write([]byte("\r\nPassword: "))
			if p, _ := line(); p == enable {
				prompt = hostname + "#"
			} else {
				_, _ = c.Write([]byte("\r\n% Bad passwords\r\n"))
			}
			_, _ = c.Write([]byte("\r\n" + prompt))
			continue
		}
		if mode == "arpfail" && (cmd == "show ip arp" || cmd == "show arp") {
			return // the session drops mid-read
		}
		_, _ = c.Write([]byte(cmd + "\r\n"))
		for _, l := range strings.Split(reply(outputs, cmd), "\n") {
			_, _ = c.Write([]byte(strings.TrimRight(l, "\r") + "\r\n"))
		}
		_, _ = c.Write([]byte(prompt))
	}
}

func serveSSH(conn net.Conn, signer ssh.Signer, outputs map[string]string) {
	defer conn.Close()
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(m ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
			if m.User() == user && string(p) == password {
				return nil, nil
			}
			return nil, errors.New("rejected")
		},
	}
	cfg.AddHostKey(signer)
	sc, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	defer sc.Close()
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		if nc.ChannelType() != "session" {
			_ = nc.Reject(ssh.UnknownChannelType, "session only")
			continue
		}
		ch, requests, err := nc.Accept()
		if err != nil {
			return
		}
		go func() {
			for req := range requests {
				if req.WantReply {
					_ = req.Reply(req.Type == "pty-req" || req.Type == "shell", nil)
				}
			}
		}()
		go shell(ch, outputs)
	}
}

func shell(ch ssh.Channel, outputs map[string]string) {
	defer ch.Close()
	prompt := hostname + "#"
	_, _ = io.WriteString(ch, "\r\n"+prompt)
	var buf bytes.Buffer
	tmp := make([]byte, 1024)
	readLine := func() (string, bool) {
		for {
			if i := bytes.IndexByte(buf.Bytes(), '\n'); i >= 0 {
				return strings.TrimRight(string(buf.Next(i+1)), "\r\n"), true
			}
			n, err := ch.Read(tmp)
			buf.Write(tmp[:n])
			if err != nil {
				return "", false
			}
		}
	}
	for {
		l, ok := readLine()
		if !ok {
			return
		}
		cmd := strings.TrimSpace(l)
		if cmd == "" {
			_, _ = io.WriteString(ch, prompt)
			continue
		}
		if strings.EqualFold(cmd, "exit") {
			_, _ = ch.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
			return
		}
		out := strings.ReplaceAll(reply(outputs, cmd), "\n", "\r\n")
		_, _ = io.WriteString(ch, cmd+"\r\n"+out+prompt)
	}
}
