// Command fakeios is visual-baseline test equipment (never part of the
// product): a simulated Cisco IOS-XE switch serving the read-only DHCP
// dialogue over Telnet and SSH, so the Diagnostics DHCP panel can be
// screenshotted against the product's real Cisco Telnet and SSH clients.
//
// Pools, bindings and ARP are generated for an event of the given size
// (synthetic 198.18.0.0/15 benchmark addresses). Credentials are fixed
// test values; the SSH host key is written to -hostkey-out so the
// screenshot driver can configure (or deliberately mismatch) it.
//
//	go run ./tools/v2/visual-baseline/fakeios -telnet 127.0.0.1:18323 -ssh 127.0.0.1:18322 -players 64 -hostkey-out key.pub
package main

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	user   = "netops"
	pass   = "visual-baseline-pw"
	enable = "visual-baseline-en"
	host   = "C9300-CORE"
)

type pool struct {
	name     string
	third    int // 198.18.<third>.0/24
	leased   int
	excluded int
}

func pools(players int) []pool {
	ps := []pool{
		{"PLAYER", 10, players + 6, 20},
		{"PRODUCTION", 20, 58, 30},
		{"BROADCAST-OB", 21, 22, 10},
		{"STAGE", 22, 31, 10},
		{"AP-MGMT", 30, 24, 10},
		{"BUSINESS", 40, 141, 10},
		// Nearly exhausted: the panel's warn / critical levels.
		{"GUEST", 50, 236, 10},
		{"REFEREE", 60, 12, 10},
		{"SPARE", 70, 0, 0},
	}
	if players <= 10 {
		ps = []pool{{"PLAYER", 10, players + 2, 20}, {"PRODUCTION", 20, 14, 30}, {"STAGE", 22, 6, 10}, {"BUSINESS", 40, 33, 10}}
	}
	return ps
}

func outputs(players int) map[string]string {
	var pb, bind, arp, excl strings.Builder
	pb.WriteString("\n")
	bind.WriteString("Bindings from all pools not associated with VRF:\nIP address      Client-ID/              Lease expiration        Type       State      Interface\n                Hardware address/\n                User name\n")
	arp.WriteString("Protocol  Address          Age (min)  Hardware Addr   Type   Interface\n")
	exp := time.Now().Add(20 * time.Hour).Format("Jan 02 2006 03:04 PM")
	auto := 0
	for i, p := range pools(players) {
		fmt.Fprintf(&pb, "Pool %s :\n Utilization mark (high/low)    : 100 / 0\n Subnet size (first/next)       : 0 / 0\n Total addresses                : 254\n Leased addresses               : %d\n Excluded addresses             : %d\n Pending event                  : none\n 1 subnet is currently in the pool :\n Current index        IP address range                    Leased/Excluded/Total\n 198.18.%d.%-3d        198.18.%d.1      - 198.18.%d.254       %-5d / %-5d / 254\n\n",
			p.name, p.leased, p.excluded, p.third, p.excluded+p.leased+1, p.third, p.third, p.leased, p.excluded)
		if p.excluded > 0 {
			fmt.Fprintf(&excl, "ip dhcp excluded-address 198.18.%d.1 198.18.%d.%d\n", p.third, p.third, p.excluded)
		}
		for j := 0; j < p.leased; j++ {
			ip := fmt.Sprintf("198.18.%d.%d", p.third, p.excluded+1+j)
			mac := fmt.Sprintf("02%02x.%02x%02x.%04x", i, p.third, j, 0x1000+j)
			fmt.Fprintf(&bind, "%-15s 01%s.%-14s %-23s Automatic  Active     Vlan%d\n", ip, mac[:4], mac[5:], exp, 100+p.third)
			fmt.Fprintf(&arp, "Internet  %-15s  %-9d  %s  ARPA   Vlan%d\n", ip, j%17, mac, 100+p.third)
			auto++
		}
	}
	// One incomplete neighbour: not shown as a lease.
	arp.WriteString("Internet  198.18.99.9      0          Incomplete      ARPA\n")
	return map[string]string{
		"terminal length 0":     "",
		"show ip dhcp pool":     pb.String(),
		"show ip dhcp conflict": "IP address        Detection method   Detection time          VRF\n198.18.50.77      Ping               " + time.Now().Add(-40*time.Minute).Format("Jan 02 2006 03:04 PM") + "\n",
		"show ip dhcp server statistics": fmt.Sprintf("Memory usage         182044\nAddress pools        %d\nDatabase agents      0\nAutomatic bindings   %d\nManual bindings      0\nExpired bindings     17\nMalformed messages   0\n",
			len(pools(players)), auto),
		"show running-config | include ^ip dhcp excluded-address": excl.String(),
		"show ip dhcp binding": bind.String(),
		"show ip arp":          arp.String(),
		"show privilege":       "Current privilege level is 15",
	}
}

// session runs the shared IOS dialogue after authentication.
func session(rw io.ReadWriter, out map[string]string, privileged bool) {
	r := bufio.NewReader(rw)
	prompt := host + ">"
	if privileged {
		prompt = host + "#"
	}
	io.WriteString(rw, "\r\n"+prompt)
	line := func() (string, bool) {
		var b []byte
		for {
			x, err := r.ReadByte()
			if err != nil {
				return "", false
			}
			if x == 255 { // Telnet IAC: skip the option reply.
				r.ReadByte()
				r.ReadByte()
				continue
			}
			if x == '\n' {
				return strings.TrimRight(string(b), "\r"), true
			}
			b = append(b, x)
		}
	}
	for {
		cmd, ok := line()
		if !ok {
			return
		}
		cmd = strings.TrimSpace(cmd)
		switch {
		case cmd == "" || cmd == " ":
			io.WriteString(rw, prompt)
			continue
		case cmd == "exit":
			return
		case cmd == "enable":
			io.WriteString(rw, "\r\nPassword: ")
			if p, _ := line(); p == enable {
				prompt = host + "#"
			} else {
				io.WriteString(rw, "\r\n% Bad passwords\r\n")
			}
			io.WriteString(rw, "\r\n"+prompt)
			continue
		}
		o, known := out[cmd]
		if !known {
			o = "                 ^\r\n% Invalid input detected at '^' marker.\r\n"
		}
		io.WriteString(rw, cmd+"\r\n")
		var b bytes.Buffer
		for _, l := range strings.Split(o, "\n") {
			b.WriteString(strings.TrimRight(l, "\r") + "\r\n")
		}
		rw.Write(b.Bytes())
		io.WriteString(rw, prompt)
	}
}

func serveTelnet(ln net.Listener, out map[string]string) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			c.SetDeadline(time.Now().Add(2 * time.Minute))
			r := bufio.NewReader(c)
			read := func() string {
				var b []byte
				for {
					x, err := r.ReadByte()
					if err != nil {
						return ""
					}
					if x == 255 {
						r.ReadByte()
						r.ReadByte()
						continue
					}
					if x == '\n' {
						return strings.TrimRight(string(b), "\r")
					}
					b = append(b, x)
				}
			}
			c.Write([]byte{255, 251, 1}) // IAC WILL ECHO
			io.WriteString(c, "\r\nUser Access Verification\r\n\r\nUsername: ")
			if read() != user {
				io.WriteString(c, "\r\n% Login invalid\r\n")
				return
			}
			io.WriteString(c, "Password: ")
			if read() != pass {
				io.WriteString(c, "\r\n% Authentication failed\r\n")
				return
			}
			session(struct {
				io.Reader
				io.Writer
			}{r, c}, out, false)
		}(c)
	}
}

func serveSSH(ln net.Listener, signer ssh.Signer, out map[string]string) {
	cfg := &ssh.ServerConfig{PasswordCallback: func(m ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		if m.User() == user && string(p) == pass {
			return nil, nil
		}
		return nil, fmt.Errorf("rejected")
	}}
	cfg.AddHostKey(signer)
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go func(c net.Conn) {
			defer c.Close()
			c.SetDeadline(time.Now().Add(2 * time.Minute))
			sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
			if err != nil {
				return
			}
			defer sc.Close()
			go ssh.DiscardRequests(reqs)
			for nc := range chans {
				if nc.ChannelType() != "session" {
					nc.Reject(ssh.UnknownChannelType, "session only")
					continue
				}
				ch, rq, err := nc.Accept()
				if err != nil {
					return
				}
				shell := make(chan struct{}, 1)
				go func() {
					for q := range rq {
						if q.WantReply {
							q.Reply(q.Type == "pty-req" || q.Type == "shell", nil)
						}
						if q.Type == "shell" {
							shell <- struct{}{}
						}
					}
				}()
				go func() {
					defer ch.Close()
					select {
					case <-shell:
					case <-time.After(5 * time.Second):
						return
					}
					session(ch, out, false)
				}()
			}
		}(c)
	}
}

func main() {
	telnetAddr := flag.String("telnet", "127.0.0.1:18323", "Telnet listen address")
	sshAddr := flag.String("ssh", "127.0.0.1:18322", "SSH listen address")
	players := flag.Int("players", 64, "event size (players)")
	keyOut := flag.String("hostkey-out", "", "write the SSH host key (authorized_keys line) here")
	flag.Parse()
	out := outputs(*players)
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		log.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		log.Fatal(err)
	}
	if *keyOut != "" {
		line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
		if err := os.WriteFile(*keyOut, []byte(line+"\n"), 0o600); err != nil {
			log.Fatal(err)
		}
	}
	tl, err := net.Listen("tcp", *telnetAddr)
	if err != nil {
		log.Fatal(err)
	}
	sl, err := net.Listen("tcp", *sshAddr)
	if err != nil {
		log.Fatal(err)
	}
	go serveTelnet(tl, out)
	log.Printf("fakeios: telnet %s ssh %s players %d", *telnetAddr, *sshAddr, *players)
	serveSSH(sl, signer, out)
}
