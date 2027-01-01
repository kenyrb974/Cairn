// Command probe is an extension for the tests. The file "mode" next to it
// says how it behaves; its page reports what the sandbox let it do.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/sdk"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

var hoard [][]byte

var portalCalls int

func main() {
	raw, _ := os.ReadFile("mode")
	mode := strings.TrimSpace(string(raw))
	switch mode {
	case "exit":
		fmt.Fprintln(os.Stderr, "goodbye")
		os.Exit(3)
	case "silent": // never answers
		time.Sleep(time.Hour)
	case "noise":
		for {
			fmt.Println("hello")
		}
	case "huge":
		fmt.Println(strings.Repeat("x", 2<<20))
		time.Sleep(time.Hour)
	}
	hung := false
	sdk.Run(sdk.Extension{
		Start: func(ctx context.Context, c *sdk.Cairn) error {
			c.Logf("started version %s", c.Info.Version)
			if mode == "spoil" {
				_ = c.Set(ctx, "x", "spoiled")
				os.Exit(4)
			}
			if mode == "crash" {
				go func() { time.Sleep(50 * time.Millisecond); panic("boom") }()
			}
			return nil
		},
		Health: func(context.Context) error {
			if hung {
				time.Sleep(time.Hour)
			}
			return nil
		},
		Event: func(ctx context.Context, c *sdk.Cairn, e protocol.Event) error {
			var n int
			_, _ = c.Get(ctx, "tries", &n)
			_ = c.Set(ctx, "tries", n+1)
			if mode == "poison" && e.Type == protocol.EventServerCreated {
				os.Exit(5)
			}
			if mode == "refuse" {
				if ok, _ := c.Get(ctx, "fixed", new(bool)); !ok {
					return errors.New("not configured")
				}
			}
			if mode == "clumsy" && n == 0 {
				return errors.New("not this time")
			}
			return c.Set(ctx, "event:"+e.Type, e)
		},
		Tasks: map[string]func(context.Context, *sdk.Cairn) error{
			"tick": func(ctx context.Context, c *sdk.Cairn) error { return c.Set(ctx, "ticked", true) },
		},
		Jobs: map[string]func(context.Context, *sdk.Cairn, *sdk.Job) error{
			"copy": func(ctx context.Context, c *sdk.Cairn, j *sdk.Job) error {
				var n int
				if err := j.Decode(&n); err != nil {
					return err
				}
				if n < 0 {
					return errors.New("the other side refused")
				}
				for i := range n {
					j.Progress(ctx, i, n)
				}
				j.Finish(ctx, n, n, fmt.Sprintf("%d copied", n))
				return nil
			},
			"wait": func(ctx context.Context, c *sdk.Cairn, j *sdk.Job) error {
				_ = c.Set(ctx, "began:"+j.Key, true)
				<-ctx.Done()
				_ = c.Set(context.WithoutCancel(ctx), "tidied:"+j.Key, true)
				return ctx.Err()
			},
			"fragile": func(ctx context.Context, c *sdk.Cairn, j *sdk.Job) error { // resumable
				if j.Attempt == 1 {
					time.Sleep(200 * time.Millisecond) // the page that started it answers first
					os.Exit(6)
				}
				j.Finish(ctx, 1, 1, fmt.Sprintf("attempt %d", j.Attempt))
				return nil
			},
			"brittle": func(ctx context.Context, c *sdk.Cairn, j *sdk.Job) error {
				time.Sleep(200 * time.Millisecond)
				os.Exit(6)
				return nil
			},
		},
		API: func(ctx context.Context, c *sdk.Cairn, p protocol.APIParams) (any, error) {
			if p.Path != "hello" {
				return nil, sdk.ErrNotFound
			}
			return map[string]string{"path": p.Path, "a": p.Query["a"]}, nil
		},
		Stop: func(ctx context.Context, c *sdk.Cairn) {
			if mode == "stubborn" {
				select {}
			}
			_ = c.Set(ctx, "stopped", true)
		},
		Collect: func(ctx context.Context, c *sdk.Cairn) (*protocol.Collected, error) {
			switch mode {
			case "collect-bad":
				return &protocol.Collected{Servers: []protocol.CollectedServer{{ID: "1", Name: "a"}, {ID: "1", Name: "b"}}}, nil
			case "collect-fail":
				return nil, errors.New("system down")
			case "connector":
				return brought(), nil
			case "shop":
				return shop(), nil
			case "files":
				return disks.list(), nil
			case "collect-more":
				return &protocol.Collected{BackupMaxAgeHours: 200,
					Backups: []protocol.CollectedBackup{{ID: "b1", Name: "daily", Status: "ok", CreatedAt: time.Now().Add(-time.Hour), VMID: "100"}},
					Zones: []protocol.CollectedZone{{Name: "example.net", Records: []protocol.CollectedRecord{
						{ID: "r1", Type: "A", Name: "www.example.net", Value: "203.0.113.9"}}}}}, nil
			}
			return &protocol.Collected{Nodes: []protocol.CollectedNode{{ID: "n1", Name: "host", Status: "online"}},
				Servers: []protocol.CollectedServer{{ID: "101", Name: "outside", NodeID: "n1", IPs: []string{"203.0.113.9"}}}}, nil
		},
		Connector: map[bool]sdk.Connector{false: connector, true: diskConnector()}[mode == "files"],
		Webhook: func(ctx context.Context, c *sdk.Cairn, p protocol.WebhookParams) error {
			if p.Body == "refuse" {
				return errors.New("not today")
			}
			return c.Set(ctx, "hook", p)
		},
		// Reports what the process of one customer was given, and could take.
		Portal: func(ctx context.Context, c *sdk.Cairn, p protocol.PortalParams) (*protocol.View, error) {
			portalCalls++
			if strings.HasPrefix(mode, "portal-fail:") && strings.HasSuffix(p.Customer.Ref, strings.TrimPrefix(mode, "portal-fail:")) {
				return nil, errors.New("not for you")
			}
			switch mode {
			case "portal-links":
				return &protocol.View{Blocks: []protocol.Block{{Type: "links", Links: []protocol.Link{{Label: "x", Path: "elsewhere"}}}}}, nil
			case "portal-hang":
				select {}
			case "portal-eat":
				b := make([]byte, 400<<20)
				for i := range b {
					b[i] = 1
				}
				time.Sleep(time.Hour)
			}
			if strings.HasPrefix(mode, "entries") {
				var mine string
				_, err := c.Get(ctx, "order", &mine)
				if err != nil {
					return nil, err
				}
				f := &protocol.Form{Name: "order", Button: "Go", Fields: []protocol.Field{{Name: "what", Label: "What", Type: "text", Required: true}, {Name: "id", Type: "hidden", Value: "7"}}}
				if mode == "entries-right" {
					f.Right = "clear"
				}
				if mode == "entries-act" { // to draw a page is not to act
					_, bad := c.Propose(ctx, protocol.ProposeParams{Action: protocol.ActionRestart, Target: p.Customer.Services[0].ID, Reason: "x"})
					list, err := c.Proposals(ctx)
					mine = fmt.Sprintf("%d %v", sdk.Code(bad), err)
					for _, x := range list {
						mine += fmt.Sprintf(" %s:%s:%v", x.Action, x.State, x.Target == p.Customer.Services[0].ID)
					}
				}
				return &protocol.View{Blocks: []protocol.Block{{Type: "text", Text: "mine=" + mine}, {Type: "form", Form: f}}}, nil
			}
			got, _ := json.Marshal(p)
			out := &protocol.View{Title: p.Lang, Blocks: []protocol.Block{{Type: "text", Text: string(got)}, {Type: "text", Text: fmt.Sprintf("calls=%d perms=%v", portalCalls, c.Info.Permissions)}}}
			for method, params := range map[string]string{
				protocol.MethodInventoryList: `{"kind":"servers"}`, protocol.MethodSourcesList: `{}`, protocol.MethodIssuesList: `{}`,
				protocol.MethodStorageGet: `{"key":"k"}`, protocol.MethodStorageSet: `{"key":"k","value":1}`, protocol.MethodStorageList: `{}`,
				protocol.MethodStorageDelete: `{"key":"k"}`, protocol.MethodAlertPublish: `{"title":"x"}`, protocol.MethodPublish: `{"event":"x"}`, protocol.MethodProposals: `{}`,
				protocol.MethodProbe:   `{"target":"pterodactyl:eu:1","protocol":"tcp"}`,
				protocol.MethodLink:    `{"from":"pterodactyl:eu:1","to":"pterodactyl:eu:2","port":25565}`,
				protocol.MethodNotify:  `{"customer":"clientxcms:main:7","key":"k","title":{"fr":"x"}}`,
				protocol.MethodPropose: `{"action":"server.restart","target":"pterodactyl:eu:1","reason":"x"}`, protocol.MethodFetch: `{"url":"https://example.org/"}`,
			} {
				var v any
				err := c.Call(ctx, method, json.RawMessage(params), &v)
				out.Blocks = append(out.Blocks, protocol.Block{Type: "text", Text: fmt.Sprintf("%s=%d", method, sdk.Code(err))})
			}
			return out, nil
		},
		// What is typed is a command.
		PortalForm: func(ctx context.Context, c *sdk.Cairn, p protocol.PortalFormParams) (*protocol.FormResult, error) {
			switch what, more, _ := strings.Cut(p.Values["what"], "|"); what {
			case "restart", "suspend", "backup", "work":
				ask := protocol.ProposeParams{Action: map[string]string{"restart": protocol.ActionRestart, "suspend": protocol.ActionSuspend, "backup": protocol.ActionBackup, "work": protocol.ActionJob}[what], Reason: "asked by the customer"}
				var out []string
				for _, s := range append(p.Customer.Services, protocol.PortalService{ID: "pterodactyl:eu:2"}) {
					if ask.Target = s.ID; what == "work" {
						ask.Target, ask.Key, ask.Args = "copy", p.Customer.Ref, json.RawMessage("2")
					}
					got, err := c.Propose(ctx, ask)
					out = append(out, fmt.Sprintf("%s,%v,%d", got.State, got.Target == ask.Target, sdk.Code(err)))
				}
				return &protocol.FormResult{Message: strings.Join(out, " ")}, nil
			case "probe": // each of theirs, then a server and a service of Bob
				var out []string
				for _, s := range append(p.Customer.Services, protocol.PortalService{ID: "pterodactyl:eu:2"}, protocol.PortalService{ID: more}) {
					got, err := c.Probe(ctx, protocol.ProbeParams{Target: s.ID, Protocol: protocol.ProbeMinecraft})
					out = append(out, fmt.Sprintf("%v,%d,%d", got.Up, got.Players, sdk.Code(err)))
				}
				return &protocol.FormResult{Message: strings.Join(out, " ")}, nil
			case "link": // its first two, then one with a service of Bob, then by reference
				mine := p.Customer.Services
				var out []string
				for _, l := range []protocol.LinkParams{{From: mine[0].ID, To: mine[1].ID}, {From: mine[0].ID, To: more}, {From: more, To: mine[0].ID}, {From: "pterodactyl:eu:1", To: mine[1].ID}, {From: mine[0].ID, To: mine[0].ID}} {
					l.Port = 25565
					got, err := c.Link(ctx, l)
					out = append(out, fmt.Sprintf("%s,%d", got.State, sdk.Code(err)))
				}
				list, err := c.Links(ctx)
				return &protocol.FormResult{Message: fmt.Sprintf("%s list=%d,%v", strings.Join(out, " "), len(list), err == nil && len(list) == 1 && list[0].From == mine[0].ID && list[0].To == mine[1].ID)}, nil
			case "who":
				return &protocol.FormResult{Message: fmt.Sprintf("%v %v", p.Collaborator, p.Sections)}, nil
			case "wrong":
				return &protocol.FormResult{Errors: map[string]string{"what": "not this one"}}, nil
			case "crash":
				os.Exit(5)
			case "hang":
				select {}
			case "others": // tries to reach what is not of this customer
				var out []string
				for _, k := range []string{"secret", "../secret", protocol.CustomerPrefix + "clientxcms:main:8/order"} {
					ok, err := c.Get(ctx, k, new(any))
					out = append(out, fmt.Sprintf("%v,%d", ok, sdk.Code(err)))
				}
				keys, err := c.Keys(ctx, "")
				out = append(out, fmt.Sprintf("%v,%d", keys, sdk.Code(err)))
				for _, m := range []string{protocol.MethodInventoryList, protocol.MethodAlertPublish, protocol.MethodPropose, protocol.MethodPublish, protocol.MethodJobStart, protocol.MethodNotify} {
					out = append(out, strconv.Itoa(sdk.Code(c.Call(ctx, m, map[string]any{}, nil))))
				}
				return &protocol.FormResult{Message: strings.Join(out, " ")}, nil
			case "fill":
				var last error
				n := 0
				for ; n < 100 && last == nil; n++ {
					last = c.Set(ctx, fmt.Sprintf("k%d", n), n)
				}
				big := c.Set(ctx, "k1", strings.Repeat("x", 17<<10))
				return &protocol.FormResult{Message: fmt.Sprintf("%d %d %d", n, sdk.Code(last), sdk.Code(big))}, nil
			default:
				return &protocol.FormResult{Message: strings.TrimSpace("took " + what + " " + p.Values["id"] + " " + p.Path)}, c.Set(ctx, "order", what)
			}
			return nil, nil
		},
		// The path of the page is a command.
		Page: func(ctx context.Context, c *sdk.Cairn, p protocol.PageParams) (*protocol.View, error) {
			say := func(v any, err error) (*protocol.View, error) {
				if err != nil {
					return text("error: " + err.Error()), nil
				}
				b, _ := json.Marshal(v)
				return text("ok: " + string(b)), nil
			}
			arg := p.Query["arg"]
			switch p.Path {
			case "hang":
				hung = true
				return say(nil, nil)
			case "crash":
				go panic("boom")
				select {}
			case "eat":
				n, _ := strconv.Atoi(arg)
				b := make([]byte, n<<20)
				for i := range b {
					b[i] = 1
				}
				hoard = append(hoard, b)
				return say(len(b), nil)
			case "share":
				n, _ := strconv.Atoi(arg)
				return say(n, share(n<<20))
			case "spin":
				// On every processor: extensions run at a low priority, and
				// a busy machine leaves little of each one.
				for range runtime.NumCPU() {
					go func() {
						for {
						}
					}()
				}
				return say(nil, nil)
			case "env":
				return say(os.Environ(), nil)
			case "read":
				b, err := os.ReadFile(arg)
				return say(len(b), err)
			case "write":
				return say(nil, os.WriteFile(arg, []byte("x"), 0o644))
			case "chmod":
				return say(nil, os.Chmod(arg, 0o777))
			case "remove":
				return say(nil, os.Remove(arg))
			case "dial":
				network, addr, _ := strings.Cut(arg, " ")
				conn, err := net.DialTimeout(network, addr, time.Second)
				if err == nil {
					conn.Close()
				}
				return say(nil, err)
			case "listen":
				l, err := net.Listen("tcp", "127.0.0.1:0")
				if err == nil {
					l.Close()
				}
				return say(nil, err)
			case "run":
				out, err := exec.Command(arg).CombinedOutput()
				return say(string(out), err)
			case "signal":
				pid, _ := strconv.Atoi(arg)
				proc, err := os.FindProcess(pid)
				if err == nil {
					err = proc.Signal(probeSignal)
				}
				return say(nil, err)
			case "call": // method and params, with another token when asked
				method, params, _ := strings.Cut(arg, " ")
				if t, ok := p.Query["token"]; ok {
					old := c.Info.Token
					c.Info.Token = t
					defer func() { c.Info.Token = old }()
				}
				var out any
				err := c.Call(ctx, method, json.RawMessage(params), &out)
				return say(out, err)
			case "config":
				return say(c.Info.Config, nil)
			case "html":
				return &protocol.View{Title: "<script>alert(1)</script>", Blocks: []protocol.Block{{Type: "text", Text: "<img src=x onerror=alert(1)>"}}}, nil
			case "bad":
				return &protocol.View{Blocks: []protocol.Block{{Type: "html", Text: "<b>"}}}, nil
			}
			return text("probe " + c.Info.Version), nil
		},
		Widget: func(_ context.Context, _ *sdk.Cairn, p protocol.PageParams) (*protocol.View, error) {
			return text(strings.TrimSpace("widget " + p.Widget + " " + p.Target)), nil
		},
		PortalWidget: func(_ context.Context, _ *sdk.Cairn, p protocol.PortalParams) (*protocol.View, error) {
			return text("home of " + p.Customer.Ref), nil
		},
	})
}

func text(s string) *protocol.View {
	return &protocol.View{Blocks: []protocol.Block{{Type: "text", Text: s}}}
}
