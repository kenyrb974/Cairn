package extension

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

const (
	commandTimeout  = 5 * time.Minute
	maxCommandBytes = 64 << 10 // of arguments
)

// commandPerm: a command runs outside `cairn web`, which holds the jobs, the
// alerts, the events and what a person approves. It keeps what it can read.
func commandPerm(p string) bool {
	return slices.Contains([]string{PermInfra, PermCustomers, PermNetwork, PermSources, PermIssues, PermCommand}, p) || strings.HasPrefix(p, netPrefix)
}

// CommandsOf lists the commands an extension may bring now.
func CommandsOf(e store.Extension) []CommandDecl {
	m, err := ManifestOf(e, e.Version)
	if err != nil || !e.Enabled || e.RevokedAt != nil || !slices.Contains(e.Granted, PermCommand) || !slices.Contains(m.Permissions, PermCommand) {
		return nil
	}
	return m.Commands
}

// Command runs a command of an extension in a process of its own, whether
// `cairn web` runs or not. s only lends its settings: it is not running.
func (a *Admin) Command(ctx context.Context, s *Supervisor, actor, id, name string, args []string) (*protocol.View, error) {
	e, err := a.Store.ExtensionByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(CommandsOf(e), func(c CommandDecl) bool { return c.Name == name }) {
		return nil, fmt.Errorf("l'extension %s n'a pas de commande %q, ou n'est pas activée", id, cut(name, 40))
	}
	if e.RestoreData {
		return nil, errors.New("ses données vont être remises comme avant : attends que cairn web l'ait relancée")
	}
	size := 0
	for _, x := range args {
		if size += len(x); !utf8.ValidString(x) || size > maxCommandBytes {
			return nil, errors.New("arguments illisibles ou de plus de 64 Kio")
		}
	}
	s.init()
	r := &runner{s: s, ext: e, log: &logFile{path: logPath(s.Dir, id)}}
	var v protocol.View
	// The arguments may name a customer: the audit log does not keep them.
	err = a.audited(ctx, actor, "command", id, name, func() error {
		ses, end, err := r.launch(ctx, e, "", true)
		if err != nil {
			return err
		}
		defer end()
		return ses.within(ctx, commandTimeout, func(c context.Context) error {
			if err := ses.conn.call(c, protocol.MethodCommand, protocol.CommandParams{Name: name, Args: append([]string{}, args...)}, &v); err != nil {
				return ses.explain(err)
			}
			return checkView(&v)
		})
	})
	if err != nil {
		return nil, err
	}
	return &v, nil
}
