package snmptest

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// SomnusEnv names the somnus-snmp program (probe/snmp) the tests use. Not
// set: those that need it are left out, the others read with this program.
const SomnusEnv = "SOMNUS_SNMP"

var somnus struct {
	sync.Mutex
	cmd *exec.Cmd
	at  string
	err error
}

// Somnus starts the program, once, and returns where it listens; "" when it
// is not given. StopSomnus ends it.
func Somnus() (string, error) {
	somnus.Lock()
	defer somnus.Unlock()
	if somnus.at != "" || somnus.err != nil || os.Getenv(SomnusEnv) == "" {
		return somnus.at, somnus.err
	}
	if somnus.at, somnus.err = FreePort(); somnus.err != nil {
		return "", somnus.err
	}
	somnus.cmd, somnus.err = StartSomnus(somnus.at)
	return somnus.at, somnus.err
}

// FreePort is a port of this computer nobody listens on.
func FreePort() (string, error) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	return l.Addr().String(), l.Close()
}

// StartSomnus starts one more, and returns once it listens.
func StartSomnus(at string) (*exec.Cmd, error) {
	cmd := exec.Command(os.Getenv(SomnusEnv), "--listen", at)
	out, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil || !strings.Contains(line, "listens on") {
		return cmd, fmt.Errorf("somnus-snmp: %q %v", line, err)
	}
	return cmd, nil
}

// StopSomnus belongs at the end of TestMain.
func StopSomnus() {
	somnus.Lock()
	defer somnus.Unlock()
	if somnus.cmd != nil && somnus.cmd.Process != nil {
		_ = somnus.cmd.Process.Kill()
		_ = somnus.cmd.Wait()
	}
}
