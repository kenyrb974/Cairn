package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/agent"
)

func init() {
	register(command{name: "agent", summary: "measure this machine and send the figures to a console", setup: agentCmd})
}

// agentCmd needs neither cairn.json nor the database: it runs on another
// machine than the console, and must hold none of its secrets.
func agentCmd(fs *flag.FlagSet) func(Env) error {
	console := fs.String("url", "", "address of the console, e.g. https://cairn.example.com (default: CAIRN_AGENT_URL)")
	tokenFile := fs.String("token-file", "", "file that holds the token of this machine (default: the variable CAIRN_AGENT_TOKEN)")
	caFile := fs.String("ca-file", "", "certificate authority of the console, when it is a private one (default: CAIRN_AGENT_CA_FILE)")
	show := fs.Bool("print", false, "show what would be sent, and send nothing")
	unit := fs.Bool("unit", false, "print the systemd service of the agent (on Windows, the script that installs it), and do nothing else")
	smart := fs.Bool("smart", false, "ask the disks about their health with smartctl, as root, and leave the answer to the agent")
	smartUnit := fs.Bool("smart-unit", false, "print the systemd service that runs -smart, and do nothing else")
	smartTimer := fs.Bool("smart-timer", false, "print the systemd timer that starts it every hour, and do nothing else")
	return func(env Env) error {
		switch {
		case *smart:
			ctx, stop := signal.NotifyContext(context.Background(), stopSignals...)
			defer stop()
			n, err := agent.SaveDrives(ctx)
			if err == nil {
				fmt.Fprintf(env.Out, "%d disk(s) read\n", n)
			}
			return err
		case *smartUnit:
			_, err := fmt.Fprint(env.Out, agent.SmartUnit)
			return err
		case *smartTimer:
			_, err := fmt.Fprint(env.Out, agent.SmartTimer)
			return err
		}
		if *unit {
			def := agent.Unit
			if runtime.GOOS == "windows" {
				def = agent.WindowsSetup
			}
			_, err := fmt.Fprint(env.Out, def)
			return err
		}
		r, err := agent.NewReader(Version)
		if err != nil {
			return err
		}
		if *show {
			r.Read()
			time.Sleep(time.Second) // the processor and the network are measured between two readings
			enc := json.NewEncoder(env.Out)
			enc.SetIndent("", "  ")
			return enc.Encode(r.Read())
		}
		if *console == "" {
			*console = env.Getenv("CAIRN_AGENT_URL")
		}
		if *caFile == "" {
			*caFile = env.Getenv("CAIRN_AGENT_CA_FILE")
		}
		token := env.Getenv("CAIRN_AGENT_TOKEN")
		if *tokenFile != "" {
			raw, err := os.ReadFile(*tokenFile)
			if err != nil {
				return fmt.Errorf("token: %w", err)
			}
			token = string(raw)
		}
		if *console == "" {
			return errors.New("-url is required")
		}
		s, err := agent.NewSender(*console, token, *caFile, Version)
		if err != nil {
			return err
		}
		run := func(ctx context.Context, logf func(string, ...any)) {
			logf("cairn agent %s: reports to %s every minute", Version, strings.TrimRight(*console, "/"))
			agent.Run(ctx, r, s, logf)
		}
		if done, err := asService(run); done {
			return err
		}
		ctx, stop := signal.NotifyContext(context.Background(), stopSignals...)
		defer stop()
		run(ctx, log.New(env.Err, "", 0).Printf) // systemd adds the time
		return nil
	}
}
