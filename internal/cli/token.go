package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

func init() {
	register(command{
		name:    "token",
		summary: "API tokens: create, list, revoke (see cairn token help)",
		sub: map[string]command{
			"create": {name: "create", summary: "create an API token (shown once)", setup: tokenCreate},
			"list":   {name: "list", summary: "list API tokens (never their secret)", setup: tokenList},
			"revoke": {name: "revoke", summary: "revoke an API token", setup: tokenRevoke},
		},
	})
}

// tokenStore opens the configured store as a token store.
func tokenStore(env Env, f *collectFlags) (store.TokenStore, store.Store, context.Context, context.CancelFunc, error) {
	s, err := f.open(env)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	ctx, cancel := f.context()
	st, err := openStore(ctx, env, s.cfg)
	if err != nil {
		cancel()
		return nil, nil, nil, nil, err
	}
	ts, ok := st.(store.TokenStore)
	if !ok {
		st.Close(ctx)
		cancel()
		return nil, nil, nil, nil, errors.New("this store cannot hold API tokens")
	}
	return ts, st, ctx, cancel, nil
}

func tokenCreate(fs *flag.FlagSet) func(Env) error {
	var f collectFlags
	f.bind(fs)
	name := fs.String("name", "", "what uses the token, e.g. grafana")
	scopes := fs.String("scopes", "", "comma separated, required: "+strings.Join(store.Scopes, ", "))
	days := fs.Int("days", 0, "expire after this many days (0: never)")
	actor := fs.String("actor", "", "who creates the token (default: system user)")
	return func(env Env) error {
		who, err := actorOf(env, *actor)
		if err != nil {
			return err
		}
		if *days < 0 {
			return errors.New("-days must be 0 or more")
		}
		var list []string
		for _, s := range strings.Split(*scopes, ",") {
			if s = strings.TrimSpace(s); s != "" {
				list = append(list, s)
			}
		}
		secret, t, err := store.NewToken(*name, list, who, time.Now(), time.Duration(*days)*24*time.Hour)
		if err != nil {
			return err
		}
		ts, st, ctx, cancel, err := tokenStore(env, &f)
		if err != nil {
			return err
		}
		defer cancel()
		defer st.Close(ctx)
		ev := store.AuditEvent{Time: time.Now().UTC(), Actor: who, Action: "token.create", Target: "token:" + t.ID, OpID: "token-" + t.ID,
			Detail: fmt.Sprintf("name=%s scopes=%s", t.Name, strings.Join(t.Scopes, ","))}
		ev.Step = store.StepIntent
		if err := st.AppendAudit(ctx, ev); err != nil {
			return fmt.Errorf("audit log unavailable, nothing created: %w", err)
		}
		if err := ts.CreateToken(ctx, t); err != nil {
			ev.Step, ev.Detail = store.StepFailed, err.Error()
			st.AppendAudit(ctx, ev)
			return err
		}
		ev.Step, ev.Time = store.StepDone, time.Now().UTC()
		if err := st.AppendAudit(ctx, ev); err != nil {
			fmt.Fprintln(env.Err, "warning: token created but the audit entry failed:", err)
		}
		fmt.Fprintf(env.Err, "Jeton %s créé pour %q, droits : %s.\n", t.ID, t.Name, strings.Join(t.Scopes, ", "))
		if t.ExpiresAt != nil {
			fmt.Fprintf(env.Err, "Expire le %s.\n", t.ExpiresAt.Local().Format("02/01/2006 15:04"))
		}
		fmt.Fprintln(env.Err, "Copie-le maintenant : il ne sera plus jamais affiché (seule son empreinte est gardée).")
		fmt.Fprintln(env.Out, secret)
		return nil
	}
}

func tokenList(fs *flag.FlagSet) func(Env) error {
	var f collectFlags
	f.bind(fs)
	return func(env Env) error {
		ts, st, ctx, cancel, err := tokenStore(env, &f)
		if err != nil {
			return err
		}
		defer cancel()
		defer st.Close(ctx)
		list, err := ts.ListTokens(ctx)
		if err != nil {
			return err
		}
		if f.json {
			return writeJSON(env.Out, list)
		}
		if len(list) == 0 {
			fmt.Fprintln(env.Out, "Aucun jeton. Crée-en un avec : cairn token create -name OUTIL -scopes billing,infra")
			return nil
		}
		tw := tabwriter.NewWriter(env.Out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNOM\tDROITS\tCRÉÉ LE\tPAR\tÉTAT")
		now := time.Now()
		for _, t := range list {
			state := "actif"
			switch {
			case t.RevokedAt != nil:
				state = "révoqué le " + t.RevokedAt.Local().Format("02/01/2006")
			case !t.Active(now):
				state = "expiré"
			case t.ExpiresAt != nil:
				state = "actif jusqu'au " + t.ExpiresAt.Local().Format("02/01/2006")
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", t.ID, t.Name, strings.Join(t.Scopes, ","), t.CreatedAt.Local().Format("02/01/2006"), t.CreatedBy, state)
		}
		return tw.Flush()
	}
}

func tokenRevoke(fs *flag.FlagSet) func(Env) error {
	var f collectFlags
	f.bind(fs)
	id := fs.String("id", "", "token id (first column of cairn token list)")
	actor := fs.String("actor", "", "who revokes the token (default: system user)")
	return func(env Env) error {
		who, err := actorOf(env, *actor)
		if err != nil {
			return err
		}
		if *id == "" {
			return errors.New("-id is required")
		}
		ts, st, ctx, cancel, err := tokenStore(env, &f)
		if err != nil {
			return err
		}
		defer cancel()
		defer st.Close(ctx)
		if _, err := ts.TokenByID(ctx, *id); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return fmt.Errorf("no token %q", *id)
			}
			return err
		}
		ev := store.AuditEvent{Time: time.Now().UTC(), Actor: who, Action: "token.revoke", Target: "token:" + *id, OpID: "revoke-" + *id, Step: store.StepIntent}
		if err := st.AppendAudit(ctx, ev); err != nil {
			return fmt.Errorf("audit log unavailable, nothing revoked: %w", err)
		}
		if err := ts.RevokeToken(ctx, *id, time.Now().UTC()); err != nil {
			ev.Step, ev.Detail = store.StepFailed, err.Error()
			st.AppendAudit(ctx, ev)
			return err
		}
		ev.Step, ev.Time = store.StepDone, time.Now().UTC()
		st.AppendAudit(ctx, ev)
		fmt.Fprintf(env.Out, "Jeton %s révoqué.\n", *id)
		return nil
	}
}
