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
	const other = games + "-2" // guarded too
	names := []string{"cng-a1", "cng-a2", "cng-b1", "cng-b2", "cng-c1", "cng-c2"}
	clean := func() {
		exec.Command("docker", append([]string{"rm", "-f"}, names...)...).Run()
		exec.Command("docker", "network", "rm", games, other).Run()
	}
	clean()
	t.Cleanup(clean)
	docker(append(network, games)...)
	docker("network", "create", "--subnet", "172.31.251.0/24", other)
	run := func(name, network string, published ...string) {
		t.Helper()
		args := []string{"run", "-d", "--name", name, "--network", network}
		for _, p := range published {
			args = append(args, "-p", p)
		}
		docker(append(args, "busybox", "sh", "-c", "mkdir /w; touch /w/index.html; httpd -p 25565 -h /w; httpd -p 9999 -h /w; exec sleep 3600")...)
	}
	start := func(name string, published int) {
		t.Helper()
		run(name, games, fmt.Sprintf("%d:25565", published))
	}
	for i, n := range names[:3] {
		start(n, 31250+i)
	}
	gateways := strings.Fields(docker("network", "inspect", "-f", "{{range .IPAM.Config}}{{.Gateway}} {{end}}", games))
	// Behind a proxy: one port for the private address of the machine only.
	var hidden []string
	for _, gw := range gateways {
		hidden = append(hidden, net.JoinHostPort(gw, "31270")+":25565")
	}
	run("cng-c1", games, hidden...)
	run("cng-c2", other)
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

	behind := func(from string, gw string, want bool) {
		t.Helper()
		reach(from, gw, 31270, want)
	}
	for _, gw := range gateways {
		behind("cng-a1", gw, true)
	}
	behind("cng-c2", gateways[0], true)

	before := firewall()
	// A published port is open to the Internet, so the guard leaves it to them
	// as Docker does: through the gateway, that depends on its version.
	published := map[string]bool{}
	for _, gw := range gateways {
		published[gw] = open("cng-b1", gw, 31251)
	}
	t.Logf("published ports, without the guard: %v", published)
	itself := map[string]bool{} // a server that calls its own address
	for _, gw := range gateways {
		itself[gw] = open("cng-c1", gw, 31270)
	}
	t.Logf("their own port, without the guard: %v", itself)
	dir := t.TempDir()
	g := NewGuard(Settings{PlanFile: dir + "/plan.json", SeenFile: dir + "/seen.json", Protect: []uint16{31260}})
	r := NewReader("/var/run/docker.sock", []string{games, other})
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
	link := Plan{[]Link{{"cng-a1", "cng-a2", 25565, "tcp"}, {"cng-b1", "cng-c1", 25565, "tcp"}}}
	pairs := 3 * len(gateways) // c1 by its address, and by its port on the machine
	write(t, g.PlanFile, link)

	// It observes: nothing is blocked, and what would be is told.
	round(Result{5, pairs, 0})
	all("cng-b1", "cng-a2", 25565, true)
	reach("cng-b1", gateways[0], 31260, true)
	behind("cng-a1", gateways[0], true)
	behind("cng-c2", gateways[0], true)
	list, err := g.Refusals(ctx)
	if err != nil || !slices.Contains(list, Refusal{"cng-b1", "cng-a2", 25565, "tcp"}) || !slices.Contains(list, Refusal{"cng-b1", "", 31260, "tcp"}) || !slices.Contains(list, Refusal{"cng-a1", "cng-c1", 25565, "tcp"}) || !slices.Contains(list, Refusal{"cng-c2", "cng-c1", 25565, "tcp"}) {
		t.Errorf("%+v %v", list, err)
	}

	g.Enforce = true
	round(Result{5, pairs, 0})
	all("cng-a1", "cng-a2", 25565, true)
	all("cng-a1", "cng-a2", 9999, false)
	all("cng-a2", "cng-a1", 25565, false)
	all("cng-b1", "cng-a2", 25565, false)
	for _, gw := range gateways {
		reach("cng-b1", gw, 31260, false)
		behind("cng-b1", gw, true)
		behind("cng-a1", gw, false)
		behind("cng-c1", gw, itself[gw])
		reach("cng-b1", gw, 31251, published[gw])
		// The machine answers to all but TCP, which IPv6 cannot do without.
		if out, err := exec.Command("docker", "exec", "cng-b1", "ping", "-c", "1", "-W", "2", gw).CombinedOutput(); err != nil {
			t.Errorf("ping %s: %v\n%s", gw, err, out)
		}
	}
	behind("cng-c2", gateways[0], false) // Docker sends it straight to c1
	for _, own := range []string{"127.0.0.1:31251", net.JoinHostPort(gateways[0], "31270")} {
		if c, err := net.DialTimeout("tcp", own, 2*time.Second); err != nil {
			t.Errorf("the machine itself: %v", err)
		} else {
			c.Close()
		}
	}

	// The address of a server goes to the one of somebody else.
	old := addresses("cng-a2")
	docker("rm", "-f", "cng-a2")
	round(Result{4, 2 * len(gateways), 1}) // the reader is told of each one that stops
	start("cng-b2", 31253)
	start("cng-a2", 31251)
	round(Result{6, pairs, 0})
	if !slices.Equal(old, addresses("cng-b2")) {
		t.Logf("the address was not used again: %v, %v", old, addresses("cng-b2"))
	}
	all("cng-a1", "cng-a2", 25565, true)
	all("cng-a1", "cng-b2", 25565, false)
	// What was refused before is still told of the one it was refused to.
	list, err = g.Refusals(ctx)
	if err != nil || !slices.Contains(list, Refusal{"cng-b1", "cng-a2", 25565, "tcp"}) || slices.ContainsFunc(list, func(x Refusal) bool { return x.From == "cng-b1" && x.To == "cng-b2" }) {
		t.Errorf("after the address changed hands: %+v %v", list, err)
	}

	// A plan nobody can read changes nothing. One without the link closes it.
	os.WriteFile(g.PlanFile, []byte(`{"links":`), 0o600)
	if _, err := g.Apply(ctx, time.Now()); err == nil {
		t.Error("half a plan was applied")
	}
	all("cng-a1", "cng-a2", 25565, true)
	write(t, g.PlanFile, Plan{})
	round(Result{6, 0, 0})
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
