//go:build linux

package netguard

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestContainers tries the guard on real containers. It changes the firewall
// of the machine it runs on, so it asks for CAIRN_TEST_NETGUARD=1, and needs
// root, nft and Docker.
func TestContainers(t *testing.T) {
	if os.Getenv("CAIRN_TEST_NETGUARD") == "" {
		t.Skip("CAIRN_TEST_NETGUARD is not set")
	}
	docker := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	firewall := func() string {
		out, err := exec.Command("nft", "list", "ruleset").Output()
		if err != nil {
			t.Fatal(err)
		}
		return regexp.MustCompile(`packets \d+ bytes \d+`).ReplaceAllString(string(out), "")
	}
	const games = "cairn-netguard-test"
	network := []string{"network", "create", "--subnet", "172.31.250.0/24"}
	six := false
	if _, err := os.Stat("/proc/sys/net/ipv6/conf/all"); err == nil {
		six = true
		network = append(network, "--ipv6", "--subnet", "fd00:ca12:250::/64")
	}
	t.Logf("IPv6: %v", six)
	names := []string{"cng-a1", "cng-a2", "cng-b1", "cng-b2"}
	clean := func() {
		exec.Command("docker", append([]string{"rm", "-f"}, names...)...).Run()
		exec.Command("docker", "network", "rm", games).Run()
	}
	clean()
	t.Cleanup(clean)
	docker(append(network, games)...)
	start := func(name string, published int) {
		t.Helper()
		docker("run", "-d", "--name", name, "--network", games, "-p", fmt.Sprintf("%d:25565", published), "busybox", "sh", "-c",
			"mkdir /w; touch /w/index.html; httpd -p 25565 -h /w; httpd -p 9999 -h /w; exec sleep 3600")
	}
	for i, n := range names[:3] {
		start(n, 31250+i)
	}
	gateways := strings.Fields(docker("network", "inspect", "-f", "{{range .IPAM.Config}}{{.Gateway}} {{end}}", games))
	addresses := func(name string) (out []string) {
		for _, a := range strings.Fields(docker("inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}} {{.GlobalIPv6Address}}{{end}}", name)) {
			if ip, err := netip.ParseAddr(a); err == nil { // without IPv6, Docker writes "invalid IP"
				out = append(out, ip.String())
			}
		}
		return out
	}
	open := func(from, to string, port int) bool {
		// Shut, it waits until the end. Open, it answers at once.
		return exec.Command("docker", "exec", from, "wget", "-q", "-T", "2", "-O", "/dev/null", "http://"+net.JoinHostPort(to, fmt.Sprint(port))+"/").Run() == nil
	}
	reach := func(from, to string, port int, want bool) {
		t.Helper()
		if got := open(from, to, port); got != want {
			t.Errorf("%s to %s port %d: open = %v, want %v", from, to, port, got, want)
		}
	}
	all := func(from, to string, port int, want bool) {
		t.Helper()
		for _, a := range addresses(to) {
			reach(from, a, port, want)
		}
	}

	// A service of the machine itself, on every address.
	l, err := net.Listen("tcp", ":31260")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go http.Serve(l, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))

	before := firewall()
	// A published port is open to the Internet, so the guard leaves it to them
	// as Docker does: through the gateway, that depends on its version.
	published := map[string]bool{}
	for _, gw := range gateways {
		published[gw] = open("cng-b1", gw, 31251)
	}
	t.Logf("published ports, without the guard: %v", published)
	dir := t.TempDir()
	g := NewGuard(Settings{PlanFile: dir + "/plan.json", SeenFile: dir + "/seen.json", Protect: []uint16{31260}})
	r := NewReader("/var/run/docker.sock", []string{games})
	ctx := context.Background()
	t.Cleanup(func() { g.Remove(ctx) })
	round := func(want Result) {
		t.Helper()
		s, err := r.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		write(t, g.SeenFile, s)
		if got, err := g.Apply(ctx, time.Now()); err != nil || got != want {
			t.Fatalf("%+v %v, want %+v", got, err, want)
		}
	}
	pairs := len(gateways)
	link := Plan{[]Link{{"cng-a1", "cng-a2", 25565, "tcp"}}}
	write(t, g.PlanFile, link)

	// It observes: nothing is blocked, and what would be is told.
	round(Result{3, pairs, 0})
	all("cng-b1", "cng-a2", 25565, true)
	reach("cng-b1", gateways[0], 31260, true)
	list, err := g.Refusals(ctx)
	if err != nil || !slices.Contains(list, Refusal{"cng-b1", "cng-a2", 25565, "tcp"}) || !slices.Contains(list, Refusal{"cng-b1", "", 31260, "tcp"}) {
		t.Errorf("%+v %v", list, err)
	}

	g.Enforce = true
	round(Result{3, pairs, 0})
	all("cng-a1", "cng-a2", 25565, true)
	all("cng-a1", "cng-a2", 9999, false)
	all("cng-a2", "cng-a1", 25565, false)
	all("cng-b1", "cng-a2", 25565, false)
	for _, gw := range gateways {
		reach("cng-b1", gw, 31260, false)
		reach("cng-b1", gw, 31251, published[gw])
		// The machine answers to all but TCP, which IPv6 cannot do without.
		if out, err := exec.Command("docker", "exec", "cng-b1", "ping", "-c", "1", "-W", "2", gw).CombinedOutput(); err != nil {
			t.Errorf("ping %s: %v\n%s", gw, err, out)
		}
	}
	if c, err := net.DialTimeout("tcp", "127.0.0.1:31251", 2*time.Second); err != nil {
		t.Errorf("the machine itself: %v", err)
	} else {
		c.Close()
	}

	// The address of a server goes to the one of somebody else.
	old := addresses("cng-a2")
	docker("rm", "-f", "cng-a2")
	start("cng-b2", 31253)
	start("cng-a2", 31251)
	round(Result{4, pairs, 0})
	if !slices.Equal(old, addresses("cng-b2")) {
		t.Logf("the address was not used again: %v, %v", old, addresses("cng-b2"))
	}
	all("cng-a1", "cng-a2", 25565, true)
	all("cng-a1", "cng-b2", 25565, false)

	// A plan nobody can read changes nothing. One without the link closes it.
	os.WriteFile(g.PlanFile, []byte(`{"links":`), 0o600)
	if _, err := g.Apply(ctx, time.Now()); err == nil {
		t.Error("half a plan was applied")
	}
	all("cng-a1", "cng-a2", 25565, true)
	write(t, g.PlanFile, Plan{})
	round(Result{4, 0, 0})
	all("cng-a1", "cng-a2", 25565, false)

	docker("rm", "-f", "cng-b2", "cng-a2")
	start("cng-a2", 31251)
	if err := g.Remove(ctx); err != nil {
		t.Fatal(err)
	}
	all("cng-b1", "cng-a2", 25565, true)
	if after := firewall(); strings.Contains(after, table) {
		t.Errorf("left behind:\n%s", after)
	} else if len(before) == 0 {
		t.Error("no firewall to compare with")
	}
}
