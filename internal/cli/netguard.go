package cli

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/netguard"
)

func init() {
	register(command{name: "netguard", summary: "keep the containers of this machine apart, except the links that are allowed", setup: netguardCmd})
}

// netguardCmd, like agentCmd, runs on another machine than the console and
// needs neither cairn.json nor the database.
func netguardCmd(fs *flag.FlagSet) func(Env) error {
	read := fs.Bool("read", false, "list the containers of Docker into -seen, and leave the firewall alone")
	socket := fs.String("docker", "/var/run/docker.sock", "socket of Docker, for -read")
	networks := fs.String("networks", "", "Docker networks to guard, separated by commas, for -read")
	seen := fs.String("seen", "/var/lib/cairn-netguard-reader/seen.json", "file that -read writes, and the guard reads")
	plan := fs.String("plan", "/etc/cairn-netguard/plan.json", "file that says which containers may reach which")
	protect := fs.String("protect", "", "TCP ports of this machine that containers may not reach, separated by commas, e.g. 22,8080")
	enforce := fs.Bool("enforce", false, "block; without it, only count what would be blocked")
	show := fs.Bool("print", false, "show the rules that would be written, and write nothing")
	refused := fs.Bool("refused", false, "list what was blocked, or would have been, for one day")
	remove := fs.Bool("remove", false, "remove every rule of the guard, and nothing else")
	users := fs.Bool("users", false, "print the accounts the services need, for systemd-sysusers, and do nothing else")
	unit := fs.Bool("unit", false, "print the systemd service of the guard, and do nothing else")
	readUnit := fs.Bool("read-unit", false, "print the systemd service that runs -read, and do nothing else")
	return func(env Env) error {
		ctx, stop := signal.NotifyContext(context.Background(), stopSignals...)
		defer stop()
		logf := log.New(env.Err, "", 0).Printf // systemd adds the time
		switch {
		case *users:
			_, err := fmt.Fprint(env.Out, netguard.Users)
			return err
		case *unit:
			_, err := fmt.Fprint(env.Out, netguard.Unit)
			return err
		case *readUnit:
			_, err := fmt.Fprint(env.Out, netguard.ReadUnit)
			return err
		case *read:
			names := split(*networks)
			if len(names) == 0 {
				return fmt.Errorf("-networks is required, e.g. -networks pterodactyl_nw")
			}
			logf("cairn netguard %s: lists the containers of %s", Version, strings.Join(names, ", "))
			netguard.NewReader(*socket, names).Follow(ctx, *seen, logf)
			return nil
		}
		s := netguard.Settings{PlanFile: *plan, SeenFile: *seen, Enforce: *enforce}
		for _, p := range split(*protect) {
			n, err := strconv.ParseUint(p, 10, 16)
			if err != nil || n == 0 {
				return fmt.Errorf("-protect: %q is not a port", p)
			}
			s.Protect = append(s.Protect, uint16(n))
		}
		g := netguard.NewGuard(s)
		switch {
		case *remove:
			if err := g.Remove(ctx); err != nil {
				return err
			}
			fmt.Fprintln(env.Out, "removed: containers reach each other as before the guard")
			return nil
		case *show:
			script, err := g.Script(time.Now())
			if err == nil {
				_, err = fmt.Fprint(env.Out, script)
			}
			return err
		case *refused:
			list, err := g.Refusals(ctx)
			if err != nil {
				return err
			}
			for _, r := range list {
				to := r.To
				if to == "" {
					to = "this machine"
				}
				fmt.Fprintf(env.Out, "%s -> %s %d/%s\n", r.From, to, r.Port, r.Protocol)
			}
			fmt.Fprintf(env.Out, "%d refusal(s)\n", len(list))
			return nil
		}
		mode := "observes, blocks nothing"
		if *enforce {
			mode = "blocks what is not allowed"
		}
		logf("cairn netguard %s: %s", Version, mode)
		g.Run(ctx, logf)
		return nil
	}
}

func split(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
}
