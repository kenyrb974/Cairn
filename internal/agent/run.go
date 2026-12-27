package agent

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/httpx"
)

// Unit is the systemd service of the agent.
//
//go:embed cairn-agent.service
var Unit string

// WindowsSetup is the PowerShell script that installs the agent as a service
// of Windows, updates it or removes it.
//
//go:embed cairn-agent.ps1
var WindowsSetup string

// SmartUnit is the service that asks the disks about their health. It needs
// root, which the agent does without.
//
//go:embed cairn-agent-smart.service
var SmartUnit string

// SmartTimer runs SmartUnit every hour.
//
//go:embed cairn-agent-smart.timer
var SmartTimer string

// Sender sends the reports to a console.
type Sender struct {
	client *httpx.Client
	url    string
}

func NewSender(console, token, caFile, version string) (*Sender, error) {
	base, err := ConsoleURL(console)
	if err != nil {
		return nil, err
	}
	if token = strings.TrimSpace(token); token == "" {
		return nil, errors.New("no token: create one in the console, under Performances, Agents")
	}
	c := httpx.New(map[string]string{"Authorization": "Bearer " + token, "User-Agent": "cairn-agent/" + version})
	if caFile != "" {
		if err := c.WithCAFile(caFile); err != nil {
			return nil, err
		}
	}
	return &Sender{c, base + Path}, nil
}

// ConsoleURL checks the address of a console for a program that sends it a
// token: that would be readable on the network without TLS, which only this
// machine itself may go without.
func ConsoleURL(console string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(console), "/"))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Scheme != "https" && u.Scheme != "http" {
		return "", errors.New("the address of the console must look like https://cairn.example.com")
	}
	if ip := net.ParseIP(u.Hostname()); u.Scheme == "http" && u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return "", errors.New("http is refused: the token would be readable on the network, use https")
	}
	return u.String(), nil
}

func (s *Sender) Send(ctx context.Context, r Report) error {
	ctx, cancel := context.WithTimeout(ctx, Every/2)
	defer cancel()
	err := s.client.Post(ctx, s.url, r, nil)
	var status *httpx.StatusError
	if errors.As(err, &status) && status.Code == http.StatusUnauthorized {
		return fmt.Errorf("the console refuses this token: it was revoked or mistyped (%w)", err)
	}
	return err
}

// Run sends a report every minute until ctx ends. A console that does not
// answer is told once in the log, and tried again at the next report.
func Run(ctx context.Context, r *Reader, s *Sender, logf func(string, ...any)) {
	r.Read() // where the counters start
	wait := 10 * time.Second
	first, failing := true, false
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = Every
		err := s.Send(ctx, r.Read())
		switch {
		case ctx.Err() != nil:
			return
		case err != nil && !failing:
			logf("report not sent, trying again every minute: %v", err)
		case err == nil && failing:
			logf("reports are sent again")
		case err == nil && first:
			logf("first report sent")
		}
		first, failing = first && err != nil, err != nil
	}
}
