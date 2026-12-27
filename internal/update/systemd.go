package update

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Unit is how a service runs Cairn. Args are as the program gets them.
type Unit struct {
	Name     string
	Program  string
	Args     []string
	User     string
	Group    string
	WorkDir  string
	Env      string   // as systemd writes it
	EnvFiles []string // full paths; a leading "-" allows a missing one
}

// parseUnit reads the answer of "systemctl show".
func parseUnit(name, show string) (*Unit, error) {
	u := &Unit{Name: name}
	for line := range strings.Lines(show) {
		k, v, _ := strings.Cut(strings.TrimRight(line, "\n"), "=")
		switch k {
		case "LoadState":
			if v == "not-found" {
				return nil, nil
			}
		case "User":
			u.User = v
		case "Group":
			u.Group = v
		case "WorkingDirectory":
			u.WorkDir = strings.TrimPrefix(v, "!")
		case "Environment":
			u.Env = v
		case "EnvironmentFiles":
			file, options, _ := strings.Cut(v, " (")
			if file == "" {
				continue
			}
			if strings.Contains(options, "ignore_errors=yes") {
				file = "-" + file
			}
			u.EnvFiles = append(u.EnvFiles, file)
		case "ExecStart":
			_, rest, ok := strings.Cut(v, "argv[]=")
			if !ok {
				continue
			}
			argv, _, _ := strings.Cut(rest, " ;")
			f := strings.Fields(argv)
			if len(f) == 0 {
				continue
			}
			u.Program, u.Args = f[0], f[1:]
		}
	}
	if !path.IsAbs(u.Program) {
		return nil, fmt.Errorf("service %s : programme introuvable dans ExecStart", name)
	}
	return u, nil
}

// flag gives the value of a flag of the service, as Go reads them.
func (u *Unit) flag(name string) string {
	for i, a := range u.Args {
		a = "-" + strings.TrimLeft(a, "-")
		if v, ok := strings.CutPrefix(a, "-"+name+"="); ok {
			return v
		}
		if a == "-"+name && i+1 < len(u.Args) {
			return u.Args[i+1]
		}
	}
	return ""
}

func (u *Unit) pass(names ...string) []string {
	var list []string
	for _, n := range names {
		if v := u.flag(n); v != "" {
			list = append(list, "-"+n, v)
		}
	}
	return list
}

func (u *Unit) config() []string { return u.pass("config") }
func (u *Unit) files() []string  { return u.pass("config", "finance", "tasks") }

// Systemd is the real Machine.
type Systemd struct{}

func command(ctx context.Context, name string, args ...string) (string, error) {
	var out, problem bytes.Buffer
	c := exec.CommandContext(ctx, name, args...)
	c.Stdout, c.Stderr = &out, &problem
	c.Env = append(os.Environ(), "LC_ALL=C")
	if err := c.Run(); err != nil {
		return "", fmt.Errorf("%s %s : %w %s", name, strings.Join(args, " "), err, strings.TrimSpace(problem.String()))
	}
	return out.String(), nil
}

func (Systemd) Unit(ctx context.Context, name string) (*Unit, error) {
	out, err := command(ctx, "systemctl", "show", name, "-p", "LoadState,User,Group,WorkingDirectory,Environment,EnvironmentFiles,ExecStart")
	if err != nil {
		return nil, err
	}
	u, err := parseUnit(name, out)
	if err != nil || u == nil || !slices.ContainsFunc(u.Args, func(a string) bool { return strings.Contains(a, "$") }) {
		return u, err
	}
	// The unit takes some from its environment (-listen ${CAIRN_LISTEN}):
	// systemd itself replaces them, by its own rules.
	var said, problem bytes.Buffer
	x := Command{Program: "/usr/bin/printf", Args: append([]string{`%s\0`}, u.Args...), Out: &said, Err: &problem}
	if err := transient(ctx, u, x); err != nil {
		return nil, fmt.Errorf("service %s : variables de ExecStart illisibles : %w %s", name, err, strings.TrimSpace(problem.String()))
	}
	u.Args = strings.Split(strings.TrimSuffix(said.String(), "\x00"), "\x00")
	return u, nil
}

func (Systemd) Start(ctx context.Context, name string) error {
	_, _ = command(ctx, "systemctl", "reset-failed", name) // too many failures would forbid it
	_, err := command(ctx, "systemctl", "start", name)
	return err
}

func (Systemd) Stop(ctx context.Context, name string) error {
	_, err := command(ctx, "systemctl", "stop", name)
	return err
}

func (Systemd) Active(ctx context.Context, name string) (bool, int, error) {
	out, err := command(ctx, "systemctl", "show", name, "-p", "ActiveState,NRestarts")
	if err != nil {
		return false, 0, err
	}
	on, n := false, 0
	for line := range strings.Lines(out) {
		k, v, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch k {
		case "ActiveState":
			on = v == "active"
		case "NRestarts":
			n, _ = strconv.Atoi(v)
		}
	}
	return on, n, nil
}

// Run goes through systemd-run: it reads the environment files as root and
// gives up its rights before the program starts, as for the service.
func (Systemd) Run(ctx context.Context, u *Unit, x Command) error {
	x.Args = slices.Clone(x.Args)
	for i, a := range x.Args {
		x.Args[i] = strings.ReplaceAll(a, "$", "$$") // nothing left to replace
	}
	return transient(ctx, u, x)
}

func transient(ctx context.Context, u *Unit, x Command) error {
	args := []string{"--quiet", "--wait", "--collect", "-p", "UMask=0077"}
	if x.Terminal {
		args = append(args, "--pty")
	} else {
		args = append(args, "--pipe")
	}
	for k, v := range map[string]string{"User": u.User, "Group": u.Group, "WorkingDirectory": u.WorkDir, "Environment": u.Env} {
		if v != "" {
			args = append(args, "-p", k+"="+v)
		}
	}
	files := u.EnvFiles
	if x.EnvFile != "" {
		files = append(files[:len(files):len(files)], x.EnvFile)
	}
	for _, f := range files {
		args = append(args, "-p", "EnvironmentFile="+f)
	}
	args = append(append(args, "--", x.Program), x.Args...)
	c := exec.CommandContext(ctx, "systemd-run", args...)
	c.Stdin, c.Stdout, c.Stderr = x.In, x.Out, x.Err
	return c.Run()
}

func (Systemd) Logs(ctx context.Context, name string, since time.Time) string {
	out, err := command(ctx, "journalctl", "-u", name, "--since", "@"+strconv.FormatInt(since.Unix(), 10), "-n", "15", "--no-pager", "-o", "cat")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func (Systemd) Ready(ctx context.Context, u *Unit) error {
	address, conf, err := u.address()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+"/readyz", nil)
	if err != nil {
		return err
	}
	t := &http.Transport{TLSClientConfig: conf} // no proxy: it is this machine
	defer t.CloseIdleConnections()
	res, err := (&http.Client{Transport: t}).Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s/readyz répond %s", address, res.Status)
	}
	return nil
}

// address is where to reach the console from here. With a certificate of
// its own, that very one is expected.
func (u *Unit) address() (string, *tls.Config, error) {
	listen := u.flag("listen")
	if listen == "" {
		listen = "127.0.0.1:8080"
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", nil, fmt.Errorf("adresse -listen %q : %w", listen, err)
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		host = "127.0.0.1"
	}
	at := net.JoinHostPort(host, port)
	file := u.flag("tls-cert")
	if file == "" {
		return "http://" + at, nil, nil
	}
	if !path.IsAbs(file) {
		file = path.Join(u.WorkDir, file)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", nil, err
	}
	b, _ := pem.Decode(raw)
	if b == nil {
		return "", nil, errors.New(file + " : certificat illisible")
	}
	cert, err := x509.ParseCertificate(b.Bytes)
	if err != nil {
		return "", nil, err
	}
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	conf := &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	switch {
	case len(cert.DNSNames) > 0:
		conf.ServerName = strings.Replace(cert.DNSNames[0], "*", "cairn", 1)
	case len(cert.IPAddresses) > 0:
		conf.ServerName = cert.IPAddresses[0].String()
	}
	return "https://" + at, conf, nil
}
