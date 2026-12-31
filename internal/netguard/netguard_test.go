package netguard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

func ips(list ...string) (out []netip.Addr) {
	for _, s := range list {
		out = append(out, netip.MustParseAddr(s))
	}
	return out
}

func seenOf(at time.Time) Seen {
	return Seen{At: at, Bridges: []string{"br0"}, Containers: []Container{
		{Name: "proxy", Addresses: ips("172.18.0.2", "fd00::2")},
		{Name: "lobby", Addresses: ips("172.18.0.3", "fd00::3"), Ports: []Published{{netip.MustParseAddr("10.0.0.1"), 25570, 25565, "tcp"}, {netip.MustParseAddr("10.0.0.1"), 8123, 8123, "tcp"}}},
		{Name: "other", Addresses: ips("172.18.0.4")}}}
}

// guard is one whose nft is only written down.
func guard(t *testing.T, s Settings) (*Guard, *[]string) {
	t.Helper()
	dir := t.TempDir()
	s.PlanFile, s.SeenFile = filepath.Join(dir, "plan.json"), filepath.Join(dir, "seen.json")
	g := NewGuard(s)
	g.proc = filepath.Join(dir, "proc")
	os.MkdirAll(g.proc+"/sys/net/bridge", 0o755)
	for _, f := range []string{"iptables", "ip6tables"} {
		os.WriteFile(g.proc+"/sys/net/bridge/bridge-nf-call-"+f, []byte("1\n"), 0o644)
	}
	var wrote []string
	comment := ""
	g.nft = func(_ context.Context, script string, args ...string) ([]byte, error) {
		if args[0] == "-j" {
			return json.Marshal(map[string]any{"nftables": []any{map[string]any{"metainfo": map[string]any{}}, map[string]any{"table": map[string]string{"family": "inet", "name": table, "comment": comment}}}})
		}
		wrote = append(wrote, script)
		if _, rest, ok := strings.Cut(script, `comment "`); ok {
			comment, _, _ = strings.Cut(rest, `"`)
		}
		return nil, nil
	}
	return g, &wrote
}

func write(t *testing.T, path string, v any) {
	t.Helper()
	if err := writeJSON(path, v); err != nil {
		t.Fatal(err)
	}
}

func TestApply(t *testing.T) {
	g, wrote := guard(t, Settings{Enforce: true, Protect: []uint16{22, 8080}})
	write(t, g.SeenFile, seenOf(now))
	write(t, g.PlanFile, Plan{[]Link{{"proxy", "lobby", 25565, ""}, {"proxy", "lobby", 25565, "tcp"}, {"proxy", "gone", 1, "udp"}}})
	r, err := g.Apply(context.Background(), now)
	if err != nil || r != (Result{3, 3, 1}) {
		t.Fatalf("%+v %v", r, err)
	}
	for _, want := range []string{`add element inet cairn_netguard bridges { "br0" }`, "pairs4 { 172.18.0.2 . 10.0.0.1 . tcp . 25570 timeout 300s, 172.18.0.2 . 172.18.0.3 . tcp . 25565 timeout 300s, ", "172.18.0.3 . 10.0.0.1 . tcp . 25570 timeout 300s", "172.18.0.3 . 172.18.0.3 . tcp . 25565 timeout 300s", "private4 { 10.0.0.1 . tcp . 25570, 10.0.0.1 . tcp . 8123 }", "behind4 { 10.0.0.1 . 172.18.0.3 . tcp . 25565, 10.0.0.1 . 172.18.0.3 . tcp . 8123 }", "pairs6 { fd00::2 . fd00::3 . tcp . 25565 timeout 300s }", "counter drop", "meta l4proto != tcp accept", "tcp dport != { 22, 8080 } accept"} {
		if !strings.Contains((*wrote)[0], want) {
			t.Errorf("%q is missing in\n%s", want, (*wrote)[0])
		}
	}
	// The table stays, only its addresses are written again.
	if _, err := g.Apply(context.Background(), now); err != nil || strings.Contains((*wrote)[1], "chain") {
		t.Errorf("%v\n%s", err, (*wrote)[1])
	}
	// Another mode is another table, replaced in one go.
	g.Enforce = false
	if _, err := g.Apply(context.Background(), now); err != nil || !strings.Contains((*wrote)[2], "delete table") || strings.Contains((*wrote)[2], "drop") {
		t.Errorf("%v\n%s", err, (*wrote)[2])
	}
}

// What cannot be trusted opens nothing, and keeps what was there.
func TestRefused(t *testing.T) {
	good := `{"links":[{"from":"proxy","to":"lobby","port":25565}]}`
	seen := func(f func(*Seen)) string {
		s := seenOf(now)
		f(&s)
		b, _ := json.Marshal(s)
		return string(b)
	}
	fine := seen(func(*Seen) {})
	for name, x := range map[string][2]string{
		"no plan":            {"", fine},
		"misspelt field":     {`{"liens":[]}`, fine},
		"cut":                {good[:20], fine},
		"port 0":             {`{"links":[{"from":"proxy","to":"lobby"}]}`, fine},
		"port too big":       {`{"links":[{"from":"proxy","to":"lobby","port":70000}]}`, fine},
		"a rule in a name":   {`{"links":[{"from":"proxy","to":"x } ; flush ruleset","port":1}]}`, fine},
		"another protocol":   {`{"links":[{"from":"proxy","to":"lobby","port":1,"protocol":"sctp } accept"}]}`, fine},
		"to itself":          {`{"links":[{"from":"proxy","to":"proxy","port":1}]}`, fine},
		"old list":           {good, seen(func(s *Seen) { s.At = now.Add(-3 * time.Minute) })},
		"list of the future": {good, seen(func(s *Seen) { s.At = now.Add(time.Hour) })},
		"address twice":      {good, seen(func(s *Seen) { s.Containers[2].Addresses = ips("172.18.0.3") })},
		"mapped address":     {good, seen(func(s *Seen) { s.Containers[2].Addresses = ips("::ffff:172.18.0.3") })},
		"name twice":         {good, seen(func(s *Seen) { s.Containers[2].Name = "lobby" })},
		"a rule in a port":   {good, seen(func(s *Seen) { s.Containers[1].Ports[0].Protocol = "x } ;" })},
		"a zone in a port":   {good, seen(func(s *Seen) { s.Containers[1].Ports[0].Address = netip.MustParseAddr("fe80::1").WithZone("x } ;") })},
		"no network":         {good, seen(func(s *Seen) { s.Bridges = nil })},
		"a rule in a bridge": {good, seen(func(s *Seen) { s.Bridges = []string{`x"; drop`} })},
	} {
		g, wrote := guard(t, Settings{Enforce: true})
		if x[0] != "" {
			os.WriteFile(g.PlanFile, []byte(x[0]), 0o600)
		}
		os.WriteFile(g.SeenFile, []byte(x[1]), 0o600)
		if _, err := g.Apply(context.Background(), now); err == nil {
			t.Errorf("%s: applied", name)
		}
		// With no table yet, the networks that are known are closed.
		all := strings.Join(*wrote, "")
		if strings.Contains(all, "timeout 300s") || strings.Contains(all, "x } ;") || strings.Contains(all, "x\"; drop") {
			t.Errorf("%s: wrote\n%s", name, all)
		}
		known := name != "no network" && name != "a rule in a bridge"
		if closed := strings.Contains(all, "counter drop"); closed != known {
			t.Errorf("%s: closed = %v", name, closed)
		}
		n := len(*wrote)
		g.Apply(context.Background(), now)
		if len(*wrote) > n {
			t.Errorf("%s: wrote again over what was there", name)
		}
	}
}

func TestKernelDoesNotShowBridges(t *testing.T) {
	g, wrote := guard(t, Settings{Enforce: true})
	write(t, g.SeenFile, seenOf(now))
	write(t, g.PlanFile, Plan{})
	for _, f := range []string{"bridge-nf-call-ip6tables", "bridge-nf-call-iptables"} {
		os.WriteFile(g.proc+"/sys/net/bridge/"+f, []byte("0\n"), 0o644)
		if _, err := g.Apply(context.Background(), now); err == nil || len(*wrote) > 0 {
			t.Errorf("%s: %v %v", f, err, *wrote)
		}
	}
}

func TestReader(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "d.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Skip(err)
	}
	driver := "bridge"
	mux := http.NewServeMux()
	mux.HandleFunc("GET /networks", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`[{"Name":"games","ID":"0123456789abcdef","Driver":"` + driver + `","Options":{}},{"Name":"named","ID":"ffff456789abcdef","Driver":"bridge","Options":{"com.docker.network.bridge.name":"br-games"}}]`))
	})
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`[{"Names":["/b"],"Ports":[{"IP":"0.0.0.0","PrivatePort":1,"PublicPort":1,"Type":"tcp"},{"IP":"::","PrivatePort":1,"PublicPort":1,"Type":"tcp"},{"IP":"203.0.113.9","PrivatePort":2,"PublicPort":2,"Type":"tcp"},{"PrivatePort":3,"Type":"tcp"},{"IP":"10.0.0.1","PrivatePort":4,"PublicPort":5,"Type":"udp"},{"IP":"100.64.0.1","PrivatePort":4,"PublicPort":5,"Type":"tcp"}],"NetworkSettings":{"Networks":{"games":{"IPAddress":"172.18.0.3","GlobalIPv6Address":"fd00::3"},"elsewhere":{"IPAddress":"10.0.0.1"}}}},
			{"Names":["/a"],"NetworkSettings":{"Networks":{"named":{"IPAddress":"172.19.0.2","GlobalIPv6Address":""}}}},
			{"Names":["/panel"],"NetworkSettings":{"Networks":{"elsewhere":{"IPAddress":"10.0.0.2"}}}}]`))
	})
	s := &http.Server{Handler: mux}
	go s.Serve(l)
	t.Cleanup(func() { s.Close() })
	got, err := NewReader(sock, []string{"games", "named"}).Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(got)
	for _, want := range []string{`"bridges":["br-0123456789ab","br-games"]`, `"containers":[{"name":"a","addresses":["172.19.0.2"]},{"name":"b","addresses":["172.18.0.3","fd00::3"],"ports":[{"address":"10.0.0.1","port":5,"inside":4,"protocol":"udp"},{"address":"100.64.0.1","port":5,"inside":4,"protocol":"tcp"}]}]`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("%s is missing in %s", want, raw)
		}
	}
	if _, err := NewReader(sock, []string{"absent"}).Read(context.Background()); err == nil {
		t.Error("a network that does not exist")
	}
	driver = "macvlan" // its traffic does not go through a bridge of ours
	if _, err := NewReader(sock, []string{"games"}).Read(context.Background()); err == nil {
		t.Error("a network that cannot be guarded")
	}
}

// refusedAt is the set of nft, with refusals of that long ago.
func refusedAt(set string, ago time.Duration, concat string) string {
	return fmt.Sprintf(`{"set":{"name":%q,"elem":[{"elem":{"val":{"concat":[%s]},"timeout":86400,"expires":%d}}]}}`, set, concat, int((refusedFor-ago)/time.Second))
}

func TestRefusals(t *testing.T) {
	g, _ := guard(t, Settings{})
	g.now = func() time.Time { return now }
	s, before := seenOf(now), seenOf(now.Add(-time.Minute))
	before.remember(Seen{})
	s.remember(before)
	write(t, g.SeenFile, s)
	sets := []string{
		refusedAt("pairs4", 0, `"172.18.0.2","172.18.0.3",6,1`),
		refusedAt("refused4", 0, `"172.18.0.4","172.18.0.3",6,25565`),
		refusedAt("refused4", 0, `"172.18.0.9","172.18.0.3","udp",19132`),
		refusedAt("refused4", 0, `"172.18.0.4","10.0.0.1","tcp",25570`),
		refusedAt("host4", 0, `"172.18.0.4",22`)}
	g.nft = func(context.Context, string, ...string) ([]byte, error) {
		return []byte(`{"nftables":[` + strings.Join(sets, ",") + `]}`), nil
	}
	got, err := g.Refusals(context.Background())
	want := []Refusal{{"172.18.0.9", "lobby", 19132, "udp"}, {"other", "", 22, "tcp"}, {"other", "lobby", 25565, "tcp"}}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("%+v %v", got, err)
	}
	g.nft = func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("no such table") }
	if _, err := g.Refusals(context.Background()); err == nil {
		t.Error("nothing guarded passes for nothing refused")
	}
}

// An address goes from one container to another: each refusal keeps the name of
// its moment, and none is guessed.
func TestRefusalsKeepNames(t *testing.T) {
	port := netip.MustParseAddr("10.0.0.1")
	list := func(at time.Duration, names ...string) Seen { // the first one has the address and the port
		s := Seen{At: now.Add(at), Bridges: []string{"br0"}}
		for i, n := range names {
			if n == "" {
				continue
			}
			c := Container{Name: n, Addresses: ips(fmt.Sprintf("172.18.0.%d", 5+i))}
			if i == 0 {
				c.Ports = []Published{{port, 25570, 25565, "tcp"}}
			}
			s.Containers = append(s.Containers, c)
		}
		return s
	}
	var last Seen
	for _, s := range []Seen{
		list(-60*time.Minute, "old", "from"),
		list(-59*time.Minute, "old", "from"),
		list(-58*time.Minute, "", "from"), // it stops
		list(-57*time.Minute, "new", "from"),
		list(-56*time.Minute, "new", "from"),
		list(-55*time.Minute, "third", "from"), // at once: whose it was in between, nobody knows
		list(-54*time.Minute, "third", "from"),
		list(-10*time.Minute, "third", "from"), // the reader was stopped
		list(-9*time.Minute, "", "from", "third"),
		list(-90*time.Second, "", "from", "third"),
		list(0, "", "from", "third"),
	} {
		s.remember(last)
		raw, _ := json.Marshal(s) // through the file, as the reader does when it restarts
		last = Seen{}
		if err := json.Unmarshal(raw, &last); err != nil {
			t.Fatal(err)
		}
	}
	g, _ := guard(t, Settings{})
	g.now = func() time.Time { return now }
	write(t, g.SeenFile, last)
	for _, x := range []struct {
		ago time.Duration
		to  string
	}{
		{23 * time.Hour, ""}, // before the first list
		{59*time.Minute + 30*time.Second, "old"},
		{58*time.Minute + 30*time.Second, "old"},
		{58 * time.Minute, ""}, // one left and the other came
		{57*time.Minute + 30*time.Second, "new"},
		{56*time.Minute + 30*time.Second, "new"},
		{55*time.Minute + 30*time.Second, ""},
		{54*time.Minute + 30*time.Second, "third"},
		{30 * time.Minute, ""},
		{9*time.Minute + 30*time.Second, "third"},
		{time.Minute, ""}, // it runs, with another address
	} {
		g.nft = func(context.Context, string, ...string) ([]byte, error) {
			return []byte(`{"nftables":[` + refusedAt("refused4", x.ago, `"172.18.0.6","172.18.0.5",6,25565`) + `,` + refusedAt("refused4", x.ago, `"172.18.0.6","10.0.0.1",6,25570`) + `]}`), nil
		}
		from := "from"
		if x.ago > time.Hour || x.ago == 30*time.Minute {
			from = "172.18.0.6"
		}
		want := []Refusal{{from, x.to, 25565, "tcp"}}
		if x.to == "" {
			want = []Refusal{{from, "10.0.0.1", 25570, "tcp"}, {from, "172.18.0.5", 25565, "tcp"}}
		}
		if got, err := g.Refusals(context.Background()); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s ago: %+v %v, want %+v", x.ago, got, err, want)
		}
	}
	// What is too old goes.
	s := Seen{At: now.Add(48 * time.Hour)}
	s.remember(last)
	if len(s.Held) != 0 {
		t.Errorf("kept: %+v", s.Held)
	}
}
