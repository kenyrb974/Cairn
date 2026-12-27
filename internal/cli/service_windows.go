package cli

import (
	"context"
	"fmt"

	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
)

// agentService is the name cairn-agent.ps1 gives to the service and to its
// source in the event log.
const agentService = "CairnAgent"

// asService runs the agent under the service manager of Windows. False when
// it was started by hand.
func asService(run func(context.Context, func(string, ...any))) (bool, error) {
	if is, err := svc.IsWindowsService(); err != nil || !is {
		return false, nil
	}
	logf := func(string, ...any) {}
	if l, err := eventlog.Open(agentService); err == nil {
		defer l.Close()
		logf = func(format string, args ...any) { _ = l.Info(1, fmt.Sprintf(format, args...)) }
	}
	return true, svc.Run(agentService, service{run, logf})
}

type service struct {
	run  func(context.Context, func(string, ...any))
	logf func(string, ...any)
}

func (s service) Execute(_ []string, asked <-chan svc.ChangeRequest, state chan<- svc.Status) (bool, uint32) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); s.run(ctx, s.logf) }()
	const accepted = svc.AcceptStop | svc.AcceptShutdown
	state <- svc.Status{State: svc.Running, Accepts: accepted}
	for {
		select {
		case r := <-asked:
			switch r.Cmd {
			case svc.Interrogate:
				state <- r.CurrentStatus
			case svc.Stop, svc.Shutdown:
				state <- svc.Status{State: svc.StopPending}
				cancel()
				<-done
				return false, 0
			}
		case <-done: // it only ends when asked to: let Windows start it again
			return true, 1
		}
	}
}
