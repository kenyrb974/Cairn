package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

func init() {
	register(command{
		name:    "user",
		summary: "console accounts: add, list, roles, disable, passwd, 2fa-off (see cairn user help)",
		sub: map[string]command{
			"add":     {name: "add", summary: "create a console account (initial password shown once)", setup: userAdd},
			"list":    {name: "list", summary: "list console accounts", setup: userList},
			"roles":   {name: "roles", summary: "change the roles of an account", setup: userRoles},
			"disable": {name: "disable", summary: "disable an account (kept for the audit log)", setup: userDisable},
			"passwd":  {name: "passwd", summary: "give an account a new password (shown once)", setup: userPasswd},
			"2fa-off": {name: "2fa-off", summary: "turn off two-factor login for an account (lost phone and recovery codes)", setup: userTOTPOff},
		},
	})
}

func userStore(env Env, f *collectFlags) (store.UserStore, store.Store, context.Context, context.CancelFunc, error) {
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
	us, ok := st.(store.UserStore)
	if !ok {
		st.Close(ctx)
		cancel()
		return nil, nil, nil, nil, errors.New("this store cannot hold accounts")
	}
	return us, st, ctx, cancel, nil
}

// audited writes an intent, runs fn, writes the result. Nothing is done
// if the intent cannot be written.
func audited(ctx context.Context, env Env, st store.Store, actor, act, target, detail string, fn func() error) error {
	ev := store.AuditEvent{Time: time.Now().UTC(), Actor: actor, Action: act, Target: target, Step: store.StepIntent,
		OpID: fmt.Sprintf("%s-%d", act, time.Now().UnixNano()), Detail: detail}
	if err := st.AppendAudit(ctx, ev); err != nil {
		return fmt.Errorf("audit log unavailable, nothing done: %w", err)
	}
	err := fn()
	ev.Time, ev.Step = time.Now().UTC(), store.StepDone
	if err != nil {
		ev.Step, ev.Detail = store.StepFailed, err.Error()
	}
	if aerr := st.AppendAudit(ctx, ev); aerr != nil && err == nil {
		fmt.Fprintln(env.Err, "warning: done, but the audit entry failed:", aerr)
	}
	return err
}

// newPassword reads one line from stdin with -password-stdin (scripts),
// otherwise draws a random one. It is never asked on the terminal, where
// it would be echoed.
func newPassword(in io.Reader, fromStdin bool) (string, bool, error) {
	if !fromStdin {
		return store.GeneratePassword(), true, nil
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && line == "" {
		return "", false, errors.New("-password-stdin: nothing on standard input")
	}
	return strings.TrimRight(line, "\r\n"), false, nil
}

func splitList(s string) []string {
	var out []string
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func userAdd(fs *flag.FlagSet) func(Env) error {
	var f collectFlags
	f.bind(fs)
	name := fs.String("name", "", "account name: lowercase letters, digits, . - _ (required)")
	roles := fs.String("roles", "", "comma separated, required: "+strings.Join(store.Roles, ", ")+" (ceo, accountant, staff and tech are jobs; billing, infra and network open one area; admin opens everything)")
	stdin := fs.Bool("password-stdin", false, "read the password from standard input instead of drawing one")
	actor := fs.String("actor", "", "who creates the account (default: system user)")
	return func(env Env) error {
		who, err := actorOf(env, *actor)
		if err != nil {
			return err
		}
		password, drawn, err := newPassword(env.In, *stdin)
		if err != nil {
			return err
		}
		u, err := store.NewUser(*name, password, splitList(*roles), who, time.Now())
		if err != nil {
			return err
		}
		us, st, ctx, cancel, err := userStore(env, &f)
		if err != nil {
			return err
		}
		defer cancel()
		defer st.Close(ctx)
		if err := audited(ctx, env, st, who, "user.create", "user:"+u.Name, "roles="+strings.Join(u.Roles, ","), func() error {
			return us.CreateUser(ctx, u)
		}); err != nil {
			return err
		}
		fmt.Fprintf(env.Err, "Compte %q créé, rôles : %s.\n", u.Name, strings.Join(u.Roles, ", "))
		if drawn {
			fmt.Fprintln(env.Err, "Mot de passe initial, affiché une seule fois (change-le dans la console, Mon compte) :")
			fmt.Fprintln(env.Out, password)
		}
		return nil
	}
}

func userList(fs *flag.FlagSet) func(Env) error {
	var f collectFlags
	f.bind(fs)
	return func(env Env) error {
		us, st, ctx, cancel, err := userStore(env, &f)
		if err != nil {
			return err
		}
		defer cancel()
		defer st.Close(ctx)
		list, err := us.ListUsers(ctx)
		if err != nil {
			return err
		}
		if f.json {
			return writeJSON(env.Out, list)
		}
		if len(list) == 0 {
			fmt.Fprintln(env.Out, "Aucun compte : la console reste en lecture seule. Crée le tien : cairn user add -name ton-nom -roles admin")
			return nil
		}
		tw := tabwriter.NewWriter(env.Out, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "COMPTE\tRÔLES\tCRÉÉ LE\tPAR\t2FA\tÉTAT")
		for _, u := range list {
			state := "actif"
			if u.DisabledAt != nil {
				state = "désactivé le " + u.DisabledAt.Local().Format("02/01/2006")
			}
			tfa := "non"
			if u.HasTOTP() {
				tfa = "oui"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", u.Name, strings.Join(u.Roles, ","), u.CreatedAt.Local().Format("02/01/2006"), u.CreatedBy, tfa, state)
		}
		return tw.Flush()
	}
}

func userRoles(fs *flag.FlagSet) func(Env) error {
	var f collectFlags
	f.bind(fs)
	name := fs.String("name", "", "account (required)")
	roles := fs.String("roles", "", "comma separated, replaces the current ones, required: "+strings.Join(store.Roles, ", "))
	actor := fs.String("actor", "", "who changes them (default: system user)")
	return func(env Env) error {
		who, err := actorOf(env, *actor)
		if err != nil {
			return err
		}
		list, err := store.CheckRoles(splitList(*roles))
		if err != nil {
			return err
		}
		us, st, ctx, cancel, err := userStore(env, &f)
		if err != nil {
			return err
		}
		defer cancel()
		defer st.Close(ctx)
		return changeRoles(ctx, env, us, st, who, *name, list)
	}
}

func changeRoles(ctx context.Context, env Env, us store.UserStore, st store.Store, who, name string, roles []string) error {
	users, err := us.ListUsers(ctx)
	if err != nil {
		return err
	}
	var target *store.User
	otherAdmin := false
	for i, u := range users {
		if u.Name == name {
			target = &users[i]
		} else if u.Can(store.RoleAdmin) {
			otherAdmin = true
		}
	}
	if target == nil {
		return fmt.Errorf("no account %q", name)
	}
	if target.Can(store.RoleAdmin) && !otherAdmin && !slices.Contains(roles, store.RoleAdmin) {
		return fmt.Errorf("%s is the only administrator: give another account the admin role first", name)
	}
	detail := "roles=" + strings.Join(target.Roles, ",") + " -> " + strings.Join(roles, ",")
	if err := audited(ctx, env, st, who, "user.roles", "user:"+name, detail, func() error {
		return us.SetRoles(ctx, name, roles)
	}); err != nil {
		return err
	}
	fmt.Fprintf(env.Out, "Rôles de %s : %s (effet immédiat dans une console en marche).\n", name, strings.Join(roles, ", "))
	return nil
}

func userDisable(fs *flag.FlagSet) func(Env) error {
	var f collectFlags
	f.bind(fs)
	name := fs.String("name", "", "account to disable (required)")
	actor := fs.String("actor", "", "who disables it (default: system user)")
	return func(env Env) error {
		who, err := actorOf(env, *actor)
		if err != nil {
			return err
		}
		us, st, ctx, cancel, err := userStore(env, &f)
		if err != nil {
			return err
		}
		defer cancel()
		defer st.Close(ctx)
		if _, err := us.UserByName(ctx, *name); err != nil {
			return fmt.Errorf("no account %q", *name)
		}
		if err := audited(ctx, env, st, who, "user.disable", "user:"+*name, "", func() error {
			return us.DisableUser(ctx, *name, time.Now().UTC())
		}); err != nil {
			return err
		}
		fmt.Fprintf(env.Out, "Compte %s désactivé (ses sessions dans une console en marche se ferment à la prochaine page).\n", *name)
		return nil
	}
}

func userPasswd(fs *flag.FlagSet) func(Env) error {
	var f collectFlags
	f.bind(fs)
	name := fs.String("name", "", "account (required)")
	stdin := fs.Bool("password-stdin", false, "read the password from standard input instead of drawing one")
	actor := fs.String("actor", "", "who changes it (default: system user)")
	return func(env Env) error {
		who, err := actorOf(env, *actor)
		if err != nil {
			return err
		}
		password, drawn, err := newPassword(env.In, *stdin)
		if err != nil {
			return err
		}
		hash, err := store.HashPassword(password)
		if err != nil {
			return err
		}
		us, st, ctx, cancel, err := userStore(env, &f)
		if err != nil {
			return err
		}
		defer cancel()
		defer st.Close(ctx)
		if _, err := us.UserByName(ctx, *name); err != nil {
			return fmt.Errorf("no account %q", *name)
		}
		if err := audited(ctx, env, st, who, "user.password", "user:"+*name, "depuis la CLI", func() error {
			return us.SetPassword(ctx, *name, hash)
		}); err != nil {
			return err
		}
		fmt.Fprintf(env.Err, "Mot de passe de %s changé.\n", *name)
		if drawn {
			fmt.Fprintln(env.Err, "Nouveau mot de passe, affiché une seule fois :")
			fmt.Fprintln(env.Out, password)
		}
		return nil
	}
}

// userTOTPOff is the way back in for someone who lost both the phone and
// the recovery codes, typically the only administrator.
func userTOTPOff(fs *flag.FlagSet) func(Env) error {
	var f collectFlags
	f.bind(fs)
	name := fs.String("name", "", "account (required)")
	actor := fs.String("actor", "", "who turns it off (default: system user)")
	return func(env Env) error {
		who, err := actorOf(env, *actor)
		if err != nil {
			return err
		}
		us, st, ctx, cancel, err := userStore(env, &f)
		if err != nil {
			return err
		}
		defer cancel()
		defer st.Close(ctx)
		u, err := us.UserByName(ctx, *name)
		if err != nil {
			return fmt.Errorf("no account %q", *name)
		}
		if !u.HasTOTP() {
			fmt.Fprintf(env.Out, "La double authentification n'est pas active pour %s.\n", *name)
			return nil
		}
		if err := audited(ctx, env, st, who, "user.2fa.off", "user:"+*name, "depuis la CLI", func() error {
			return us.SetTOTP(ctx, *name, "", nil, nil)
		}); err != nil {
			return err
		}
		fmt.Fprintf(env.Out, "Double authentification retirée pour %s : connexion avec le mot de passe seul, à réactiver dans Mon compte.\n", *name)
		return nil
	}
}
