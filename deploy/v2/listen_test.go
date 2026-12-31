package v2deploy

import (
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// lanIPv4 is an address of this machine other computers would use.
func lanIPv4(t *testing.T) string {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	must(t, err)
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil && n.IP.IsGlobalUnicast() {
			return n.IP.String()
		}
	}
	t.Skip("no LAN address on this machine")
	return ""
}

func (s stage) listen() string {
	m := regexp.MustCompile(`"listen": "([^"]*)"`).FindStringSubmatch(read(s.t, filepath.Join(s.root, "etc/monitor-v2/config.json")))
	if m == nil {
		return ""
	}
	return m[1]
}

// A fresh Standalone install answers on the server's own IP and says so; a
// Shadow install refuses to. The address is changed only on request, by a
// re-install or an upgrade, and a rollback returns to the old one.
func TestInstallServesTheLANByServerIP(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	ip := lanIPv4(t)
	pkg := makeStandaloneMockPackage(t, "2.0.0-rc.lan1")
	next := clonePackage(t, pkg, "2.0.0-rc.lan2")

	shadow := stage{t: t, root: t.TempDir()}
	if out, err := shadow.script(pkg, "install.sh", "--mode", "shadow", "--listen", "0.0.0.0:8088"); err == nil || !strings.Contains(out, "loopback only") {
		t.Fatalf("shadow install opened to the LAN: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(shadow.root, "opt/monitor-v2/current")); err == nil {
		t.Fatal("a refused install left a release behind")
	}
	shadow.ok(pkg, "install.sh", "--mode", "shadow")
	// Its configuration would stay a shadow one, which never sends.
	if out, err := shadow.script(pkg, "install.sh", "--mode", "standalone"); err == nil || !strings.Contains(out, "installed in shadow mode") {
		t.Fatalf("a shadow install turned into standalone by half: %v\n%s", err, out)
	}
	if got := shadow.listen(); got != "127.0.0.1:8080" {
		t.Fatalf("shadow listen: %s", got)
	}

	s := stage{t: t, root: t.TempDir()}
	for _, bad := range []string{"8088", "monitor.local:8088", ":8088", "0.0.0.0:", "0.0.0.0:web"} {
		if out, err := s.script(pkg, "install.sh", "--mode", "standalone", "--listen", bad); err == nil || !strings.Contains(out, "IP:port") {
			t.Fatalf("--listen %s: %v\n%s", bad, err, out)
		}
	}
	// Without --mode it runs by itself.
	out := s.ok(pkg, "install.sh")
	if got := s.listen(); got != "0.0.0.0:8088" {
		t.Fatalf("standalone listen: %s", got)
	}
	if !strings.Contains(out, "http://"+ip+":8088\n") {
		t.Fatalf("the install does not name the address to open (%s):\n%s", ip, out)
	}
	if !strings.Contains(out, "install.sh --mode standalone") || !strings.Contains(out, "No administrator yet") {
		t.Fatalf("an unattended install does not say how to create the administrator:\n%s", out)
	}

	// The installed program really answers there. (Another free port: 8088
	// may be taken on the machine running the test.)
	_, port, _ := net.SplitHostPort(freePort(t))
	s.ok(pkg, "install.sh", "--mode", "standalone", "--listen", "0.0.0.0:"+port)
	if got := s.listen(); got != "0.0.0.0:"+port {
		t.Fatalf("re-install with --listen: %s", got)
	}
	serve := exec.Command(filepath.Join(s.root, "opt/monitor-v2/current/bin/monitor"), "serve", "-config", filepath.Join(s.root, "etc/monitor-v2/config.json"))
	serve.Env = append(os.Environ(), "MONITOR_DATA_DIR="+filepath.Join(s.root, "var/lib/monitor-v2"))
	must(t, serve.Start())
	ready := false
	for i := 0; i < 100 && !ready; i++ {
		if resp, err := http.Get("http://" + net.JoinHostPort(ip, port) + "/healthz"); err == nil {
			resp.Body.Close()
			ready = resp.StatusCode == http.StatusOK
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = serve.Process.Signal(os.Interrupt)
	_ = serve.Wait()
	if !ready {
		t.Fatalf("no answer on http://%s:%s", ip, port)
	}

	// An address that only looks right is refused before the configuration
	// is touched or anything is stopped: a saved address always starts.
	before := read(t, filepath.Join(s.root, "etc/monitor-v2/config.json"))
	for _, bad := range []string{"127.999.0.1:8088", "300.1.1.1:8088", "::8088", "0.0.0.0:99999"} {
		for _, run := range [][]string{{pkg, "install.sh", "--mode", "standalone"}, {next, "upgrade.sh"}} {
			if out, err := s.script(run[0], run[1], append(run[2:], "--listen", bad)...); err == nil || !strings.Contains(out, "not usable") {
				t.Fatalf("%s --listen %s: %v\n%s", run[1], bad, err, out)
			}
			if after := read(t, filepath.Join(s.root, "etc/monitor-v2/config.json")); after != before || s.link("current") != "releases/2.0.0-rc.lan1" {
				t.Fatalf("%s --listen %s changed the installation:\n%s", run[1], bad, after)
			}
		}
	}

	// Without --listen nothing moves; an installation still on loopback is
	// told how to open up instead of being opened silently.
	s.ok(pkg, "install.sh", "--mode", "standalone", "--listen", "127.0.0.1:8080")
	out = s.ok(next, "upgrade.sh")
	if s.listen() != "127.0.0.1:8080" || !strings.Contains(out, "--listen 0.0.0.0:8088") {
		t.Fatalf("upgrade changed the address or hid the way to open it: %s\n%s", s.listen(), out)
	}
	s.ok(next, "rollback.sh", "--level", "program")
	out = s.ok(next, "upgrade.sh", "--listen", "0.0.0.0:8088")
	if s.listen() != "0.0.0.0:8088" || !strings.Contains(out, "http://"+ip+":8088\n") {
		t.Fatalf("upgrade --listen: %s\n%s", s.listen(), out)
	}
	s.ok(next, "rollback.sh", "--level", "program")
	if got := s.listen(); got != "127.0.0.1:8080" {
		t.Fatalf("rollback kept the new address: %s", got)
	}
	// A shadow instance cannot be opened by an upgrade either.
	if out, err := shadow.script(next, "upgrade.sh", "--listen", "0.0.0.0:8088"); err == nil || !strings.Contains(out, "loopback only") {
		t.Fatalf("shadow upgrade opened to the LAN: %v\n%s", err, out)
	}
}

// Another program still running on 8088 would answer the readiness check in
// our place.
func TestInstallRefusesAnOccupiedPort(t *testing.T) {
	busy, err := net.Listen("tcp", "0.0.0.0:0")
	must(t, err)
	defer busy.Close()
	_, port, _ := net.SplitHostPort(busy.Addr().String())
	lib := filepath.Join(repoRoot(t), "deploy", "v2", "lib.sh")
	check := func(addr string) (string, error) {
		out, err := exec.Command("bash", "-euo", "pipefail", "-c", `source "$1"; require_free_port "$2"; echo free`, "_", lib, addr).CombinedOutput()
		return string(out), err
	}
	if out, err := check("0.0.0.0:" + port); err == nil || !strings.Contains(out, "already in use") {
		t.Fatalf("occupied port accepted: %v %s", err, out)
	}
	if out, err := check(freePort(t)); err != nil || !strings.Contains(out, "free") {
		t.Fatalf("free port refused: %v %s", err, out)
	}
}

// installInTerminal runs install.sh on a pseudo terminal and types input.
func (s stage) installInTerminal(pkg, input string) string {
	s.t.Helper()
	if _, err := exec.LookPath("script"); err != nil {
		s.t.Skip("script (util-linux) not available")
	}
	line := "bash " + filepath.Join(pkg, "deploy", "install.sh") + " --root " + s.root + " --no-systemd --no-user --mode standalone >" + filepath.Join(s.root, "stdout.log")
	cmd := exec.Command("script", "-qec", line, "/dev/null")
	stdin, err := cmd.StdinPipe()
	must(s.t, err)
	var out strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &out
	must(s.t, cmd.Start())
	// Typed ahead: the terminal keeps the lines until the script asks.
	_, err = stdin.Write([]byte(input))
	must(s.t, err)
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err = <-done:
	case <-time.After(2 * time.Minute):
		_ = cmd.Process.Kill()
		s.t.Fatalf("install did not finish:\n%s", out.String())
	}
	if err != nil {
		s.t.Fatalf("install in a terminal: %v\n%s", err, out.String())
	}
	return out.String()
}

// The installer creates the first administrator itself: with the typed
// password, or a random one shown once on the terminal and stored nowhere.
func TestInstallCreatesTheFirstAdministrator(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	pkg := makeStandaloneMockPackage(t, "2.0.0-rc.admin1")

	typed := stage{t: t, root: t.TempDir()}
	const pw = "typed by the operator"
	// A mismatch and a short password are asked again.
	out := typed.installInTerminal(pkg, pw+"\nsomething else 1\nshort\nshort\n"+pw+"\n"+pw+"\n")
	if !strings.Contains(out, "Administrator created: admin") || !strings.Contains(typed.monitor("admin-status"), `"admins":1`) {
		t.Fatalf("no administrator:\n%s", out)
	}
	if out = typed.installInTerminal(pkg, "\n"); strings.Contains(out, "Password") {
		t.Fatalf("a second install asks again:\n%s", out)
	}

	random := stage{t: t, root: t.TempDir()}
	out = random.installInTerminal(pkg, "\n")
	m := regexp.MustCompile(`Password: ([0-9a-f]{4}(?:-[0-9a-f]{4}){3})\s`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no generated password shown:\n%s", out)
	}
	for _, s := range []stage{typed, random} {
		must(t, filepath.WalkDir(s.root, func(path string, d os.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() || strings.Contains(path, "/releases/") {
				return err
			}
			if raw := read(t, path); strings.Contains(raw, pw) || strings.Contains(raw, m[1]) {
				t.Errorf("password stored in %s", path)
			}
			return nil
		}))
	}
}
