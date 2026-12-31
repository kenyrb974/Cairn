package netguard

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

// table is ours alone: applying replaces it at once, removing deletes it, and
// the rules of Docker are never touched. A packet our chain drops stays
// dropped whatever Docker says, and one it accepts still goes through Docker.
const table = "cairn_netguard"

// Permit is how long a permission holds without the guard: a dead guard must
// not leave an address open to the next container that gets it.
const Permit = 5 * time.Minute

// refusedFor is how long a refusal is kept, from the last time it happened.
const refusedFor = 24 * time.Hour // "timeout 1d" in the rules

// Settings of a guard. The console never decides Enforce: the person who runs
// the machine does.
type Settings struct {
	PlanFile, SeenFile string
	StatusFile         string   // what the console is told; "" for nothing
	Enforce            bool     // false: count what would be blocked
	Protect            []uint16 // TCP ports of the machine containers may not reach
}

// Guard writes the firewall.
type Guard struct {
	Settings
	nft  func(ctx context.Context, script string, args ...string) ([]byte, error)
	proc string // /proc, or a copy in the tests
	now  func() time.Time
}

func NewGuard(s Settings) *Guard {
	return &Guard{Settings: s, nft: runNft, proc: "/proc", now: time.Now}
}

func runNft(ctx context.Context, script string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nft", args...)
	cmd.Stdin = strings.NewReader(script)
	var out, bad bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &bad
	if err := cmd.Run(); err != nil {
		if line, _, _ := strings.Cut(strings.TrimSpace(bad.String()), "\n"); line != "" {
			return nil, fmt.Errorf("nft: %s", line)
		}
		return nil, fmt.Errorf("nft: %w", err)
	}
	return out.Bytes(), nil
}

// rules is the table without its addresses. Its comment says which one it is.
func (g *Guard) rules() string {
	verdict, mode := "", "observe"
	if g.Enforce {
		verdict, mode = "drop", "enforce"
	}
	ports := make([]string, len(g.Protect))
	for i, p := range g.Protect {
		ports[i] = strconv.Itoa(int(p))
	}
	comment := fmt.Sprintf("%s v2 ports %s", mode, strings.Join(ports, ","))
	var b strings.Builder
	line := func(f string, args ...any) { fmt.Fprintf(&b, f+"\n", args...) }
	line("table inet %s {", table)
	line("comment %q", comment)
	line("set bridges { type ifname; }")
	for _, v := range []string{"4", "6"} {
		line("set pairs%s { type ipv%s_addr . ipv%s_addr . inet_proto . inet_service; flags timeout; }", v, v, v)
		line("set private%s { type ipv%s_addr . inet_proto . inet_service; }", v, v)                // published for the machine or its network only
		line("set behind%s { type ipv%s_addr . ipv%s_addr . inet_proto . inet_service; }", v, v, v) // the same, once Docker gave the address of the container
		line("set refused%s { type ipv%s_addr . ipv%s_addr . inet_proto . inet_service; flags dynamic,timeout; size 4096; timeout 1d; }", v, v, v)
		line("set host%s { type ipv%s_addr . inet_service; flags dynamic,timeout; size 4096; timeout 1d; }", v, v)
	}
	line("chain linked {")
	line("ip saddr . ip daddr . meta l4proto . th dport @pairs4 accept")
	line("ip6 saddr . ip6 daddr . meta l4proto . th dport @pairs6 accept")
	line("ct state new meta l4proto { tcp, udp } update @refused4 { ip saddr . ip daddr . meta l4proto . th dport }")
	line("ct state new meta l4proto { tcp, udp } update @refused6 { ip6 saddr . ip6 daddr . meta l4proto . th dport }")
	line("counter %s", verdict)
	line("}")
	// Between containers. A bridged packet only comes here with br_netfilter.
	line("chain between {")
	line("type filter hook forward priority filter - 5; policy accept;")
	line("iifname != @bridges accept")
	line("oifname != @bridges accept")
	// Through a published port: open to the Internet anyway, unless private.
	line("meta nfproto ipv4 ct status dnat ct original ip daddr . ip daddr . meta l4proto . th dport != @behind4 accept")
	line("meta nfproto ipv6 ct status dnat ct original ip6 daddr . ip6 daddr . meta l4proto . th dport != @behind6 accept")
	line("ct direction reply accept")
	line("ct state related accept")
	line("icmpv6 type { nd-neighbor-solicit, nd-neighbor-advert } accept") // the ARP of IPv6; no container is a router
	line("jump linked")
	line("}")
	// Docker itself carries what a container sends to a port published by
	// another one of its network.
	line("chain to_host {")
	line("type filter hook input priority filter - 5; policy accept;")
	line("iifname != @bridges accept")
	line("ct direction reply accept")
	line("ip daddr . meta l4proto . th dport @private4 jump linked")
	line("ip6 daddr . meta l4proto . th dport @private6 jump linked")
	if len(ports) > 0 {
		line("meta l4proto != tcp accept") // IPv6 finds its neighbours with ICMP: without it, the machine loses the containers
		line("tcp dport != { %s } accept", strings.Join(ports, ", "))
		line("ct state new update @host4 { ip saddr . tcp dport }")
		line("ct state new update @host6 { ip6 saddr . tcp dport }")
		line("counter %s", verdict)
	}
	line("}")
	line("}")
	return b.String()
}

// fill gives the addresses. Emptied and filled in one go: no packet falls in
// between.
func fill(s Seen, pairs []pair) string {
	var b strings.Builder
	set := func(name string, items []string) {
		fmt.Fprintf(&b, "flush set inet %s %s\n", table, name)
		for chunk := range slices.Chunk(items, 500) {
			fmt.Fprintf(&b, "add element inet %s %s { %s }\n", table, name, strings.Join(chunk, ", "))
		}
	}
	var bridges, four, six []string
	for _, x := range s.Bridges {
		bridges = append(bridges, strconv.Quote(x))
	}
	for _, p := range pairs {
		item := fmt.Sprintf("%s timeout %ds", p, int(Permit.Seconds()))
		if p.from.Is4() {
			four = append(four, item)
		} else {
			six = append(six, item)
		}
	}
	var private4, private6, behind4, behind6 []string
	for _, c := range s.Containers {
		for _, p := range c.Ports {
			if !p.ok() { // of a list that was refused
				continue
			}
			hosts, behind := &private6, &behind6
			if p.Address.Is4() {
				hosts, behind = &private4, &behind4
			}
			*hosts = append(*hosts, p.key())
			for _, a := range c.Addresses {
				if usable(a) && a.Is4() == p.Address.Is4() {
					*behind = append(*behind, fmt.Sprintf("%s . %s . %s . %d", p.Address, a, p.Protocol, p.Inside))
				}
			}
		}
	}
	set("bridges", bridges)
	set("private4", private4)
	set("private6", private6)
	set("behind4", behind4)
	set("behind6", behind6)
	set("pairs4", four)
	set("pairs6", six)
	return b.String()
}

// Script is all the guard would write, for a person to read.
func (g *Guard) Script(now time.Time) (string, error) {
	s, pairs, _, err := g.wanted(now)
	if err != nil {
		return "", err
	}
	return g.rules() + fill(s, slices.Concat(pairs, selves(s))), nil
}

func (g *Guard) wanted(now time.Time) (Seen, []pair, int, error) {
	var s Seen
	if err := readJSON(g.SeenFile, &s); err != nil {
		return s, nil, 0, fmt.Errorf("containers: %w", err)
	}
	if err := s.check(now); err != nil {
		return s, nil, 0, err
	}
	var p Plan
	if err := readJSON(g.PlanFile, &p); err != nil {
		return s, nil, 0, fmt.Errorf("plan: %w", err)
	}
	if err := p.Check(); err != nil {
		return s, nil, 0, fmt.Errorf("plan: %w", err)
	}
	pairs, missing := resolve(p, s)
	return s, pairs, missing, nil
}

// bridged checks that the kernel shows bridged packets to the firewall.
// Without it the rules would be there, and stop nothing.
func (g *Guard) bridged() error {
	for _, f := range []string{"bridge-nf-call-iptables", "bridge-nf-call-ip6tables"} {
		raw, err := os.ReadFile(g.proc + "/sys/net/bridge/" + f)
		if err != nil {
			return fmt.Errorf("the module br_netfilter is not loaded: containers would not be kept apart (%w)", err)
		}
		if strings.TrimSpace(string(raw)) != "1" {
			return fmt.Errorf("net.bridge.%s is not 1: containers would not be kept apart", f)
		}
	}
	return nil
}

// Result is what one round did.
type Result struct {
	Containers, Pairs int
	Missing           int // links that wait for a container
}

// Apply does one round: the table when it is missing or another one, then the
// addresses. On an error what was there stays, and permissions end by
// themselves after Permit.
func (g *Guard) Apply(ctx context.Context, now time.Time) (Result, error) {
	var r Result
	if err := g.bridged(); err != nil {
		return r, err
	}
	have, err := g.comment(ctx)
	if err != nil {
		return r, err
	}
	rules := g.rules()
	same := strings.Contains(rules, "comment "+strconv.Quote(have)+"\n")
	s, pairs, missing, bad := g.wanted(now)
	if bad != nil && (same || !s.bridgesOK()) {
		return r, bad
	}
	// The machine has just started, and the list is the one from before: the
	// networks are known, so they are closed at once, without any permission.
	open := slices.Concat(pairs, selves(s))
	if bad != nil {
		open = nil
	}
	script := fill(s, open)
	if !same {
		script = fmt.Sprintf("table inet %s {}\ndelete table inet %s\n", table, table) + rules + script
	}
	if _, err := g.nft(ctx, script, "-f", "-"); err != nil {
		return r, err
	}
	if bad != nil {
		return r, bad
	}
	return Result{len(s.Containers), len(pairs), missing}, nil
}

type nftDoc struct {
	Nftables []struct {
		Table *struct {
			Family, Name, Comment string
		}
		Set *struct {
			Name string
			Elem []json.RawMessage
		}
	}
}

func (g *Guard) comment(ctx context.Context) (string, error) {
	raw, err := g.nft(ctx, "", "-j", "list", "tables")
	if err != nil {
		return "", err
	}
	var doc nftDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return "", fmt.Errorf("nft: %w", err)
	}
	for _, x := range doc.Nftables {
		if t := x.Table; t != nil && t.Family == "inet" && t.Name == table {
			return t.Comment, nil
		}
	}
	return "", nil
}

// Remove deletes the table, and nothing else.
func (g *Guard) Remove(ctx context.Context) error {
	_, err := g.nft(ctx, fmt.Sprintf("table inet %s {}\ndelete table inet %s\n", table, table), "-f", "-")
	return err
}

// Refusal is a connection that was blocked, or would have been.
type Refusal struct {
	From     string `json:"from" bson:"from"` // a container
	To       string `json:"to" bson:"to"`     // the same, or "" for the machine itself
	Port     uint16 `json:"port" bson:"port"`
	Protocol string `json:"protocol" bson:"protocol"`
}

// Refusals lists those of the last day, with the names of that moment: an
// address may belong to somebody else since. It stays an address when nobody
// can tell whose it was.
func (g *Guard) Refusals(ctx context.Context) ([]Refusal, error) {
	var s Seen
	if err := readJSON(g.SeenFile, &s); err != nil {
		return nil, err
	}
	had := s.holders()
	raw, err := g.nft(ctx, "", "-j", "-n", "list", "table", "inet", table)
	if err != nil {
		return nil, err
	}
	var doc nftDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("nft: %w", err)
	}
	now := g.now()
	var out []Refusal
	for _, x := range doc.Nftables {
		if x.Set == nil {
			continue
		}
		between, host := strings.HasPrefix(x.Set.Name, "refused"), strings.HasPrefix(x.Set.Name, "host")
		if !between && !host {
			continue
		}
		for _, e := range x.Set.Elem {
			var el struct {
				Elem struct {
					Val     struct{ Concat []any }
					Expires *int64 // seconds; each refusal puts it back to refusedFor
				}
			}
			if json.Unmarshal(e, &el) != nil {
				continue
			}
			c := el.Elem.Val.Concat
			var at time.Time // unknown: no name is sure
			if x := el.Elem.Expires; x != nil {
				at = now.Add(time.Duration(*x)*time.Second - refusedFor)
			}
			name := func(v any) string {
				ip, err := netip.ParseAddr(fmt.Sprint(v))
				if err != nil {
					return "?"
				}
				if h, ok := had.at(ip.String(), at); ok {
					return h.Name
				}
				return ip.String()
			}
			r := Refusal{Protocol: "tcp"}
			switch {
			case between && len(c) == 4:
				r.From, r.To, r.Protocol = name(c[0]), name(c[1]), protocolName(c[2])
			case host && len(c) == 2:
				r.From = name(c[0])
			default:
				continue
			}
			port, ok := c[len(c)-1].(float64)
			if !ok || port < 0 || port > 65535 {
				continue
			}
			r.Port = uint16(port)
			if between {
				if h, ok := had.at(fmt.Sprintf("%v . %s . %d", c[1], r.Protocol, r.Port), at); ok {
					r.To, r.Port = h.Name, h.Inside
				}
			}
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b Refusal) int { return strings.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
	return slices.Compact(out), nil
}

func protocolName(v any) string {
	switch s := fmt.Sprint(v); s {
	case "6", "tcp":
		return "tcp"
	case "17", "udp":
		return "udp"
	default:
		return s
	}
}

// Run applies every ten seconds, and at once when a file changes, until ctx
// ends. The rules stay after it: stopping the guard must not open the doors.
func (g *Guard) Run(ctx context.Context, logf func(string, ...any)) {
	var told, status string
	var stated time.Time
	var applied time.Time
	var stamp [2]time.Time
	for {
		now := [2]time.Time{changed(g.PlanFile), changed(g.SeenFile)}
		if now != stamp || time.Since(applied) >= 10*time.Second {
			stamp, applied = now, time.Now()
			r, err := g.Apply(ctx, time.Now())
			if ctx.Err() != nil {
				return
			}
			say := fmt.Sprintf("%d container(s), %d permission(s), %d link(s) waiting for a container", r.Containers, r.Pairs, r.Missing)
			if err != nil {
				say = fmt.Sprintf("NOT applied, permissions end within %s: %v", Permit, err)
			}
			if say != told {
				logf("%s", say)
				told = say
			}
			if say != status || time.Since(stated) >= time.Minute {
				if err := g.tell(ctx, r, err); err != nil && ctx.Err() == nil {
					logf("status not written: %v", err)
				}
				status, stated = say, time.Now()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func changed(path string) time.Time {
	if st, err := os.Stat(path); err == nil {
		return st.ModTime()
	}
	return time.Time{}
}
