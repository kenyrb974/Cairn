package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

// Système space: API tokens and accounts. Every change is audited with an
// intent before and a result after, like the actions on the sources.

// audited runs fn between an intent and a result entry. Nothing is done
// when the intent cannot be written.
func (s *Server) audited(ctx context.Context, actor, act, target, detail string, fn func() error) error {
	opID := randomToken()[:12]
	ev := store.AuditEvent{Time: s.Now().UTC(), Actor: actor, Action: act, Target: target, Step: store.StepIntent, OpID: opID, Detail: detail}
	if err := s.Store.AppendAudit(ctx, ev); err != nil {
		return fmt.Errorf("journal d'audit indisponible, rien n'a été fait : %w", err)
	}
	err := fn()
	ev.Time, ev.Step = s.Now().UTC(), store.StepDone
	if err != nil {
		ev.Step, ev.Detail = store.StepFailed, err.Error()
	}
	// The result is written even when ctx is what stopped fn.
	end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if aerr := s.Store.AppendAudit(end, ev); aerr != nil {
		s.Logf("web: audit: %v", aerr)
	}
	return err
}

// --- my account --------------------------------------------------------------------------

type accountData struct {
	User      store.User
	Error     string // password form
	TOTPError string // two-factor forms
	CodesLeft int
	Required  bool
	External  []accountExternal
	LinkError string // external sign-in form
}

func (s *Server) accountView(r *http.Request, problem, totpProblem string) view {
	_, snap, _ := s.loadInventory(r.Context())
	u := viewerOf(r).User
	return view{Title: "Mon compte", Nav: "account", Snapshot: snap, Back: "/compte", Data: accountData{User: u, Error: problem,
		TOTPError: totpProblem, CodesLeft: len(u.RecoveryCodes), Required: s.RequireTOTP, External: s.accountExternal(u)}}
}

func (s *Server) account(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "account", s.accountView(r, "", ""))
}

func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	v := viewerOf(r)
	us, ok := s.userStore()
	if !ok {
		s.fail(w, r, errors.New("no user store"))
		return
	}
	current, next, again := r.PostFormValue("current"), r.PostFormValue("new"), r.PostFormValue("again")
	if !s.loginLimiter.allow("pw:"+v.Name(), s.Now()) {
		s.render(w, r, http.StatusTooManyRequests, "account", s.accountView(r, "Trop de tentatives. Réessaie dans une minute.", ""))
		return
	}
	if !store.CheckPassword(v.User.PasswordHash, current) {
		s.render(w, r, http.StatusUnprocessableEntity, "account", s.accountView(r, "Mot de passe actuel incorrect.", ""))
		return
	}
	if next != again {
		s.render(w, r, http.StatusUnprocessableEntity, "account", s.accountView(r, "Les deux nouveaux mots de passe sont différents.", ""))
		return
	}
	if next == current {
		s.render(w, r, http.StatusUnprocessableEntity, "account", s.accountView(r, "Le nouveau mot de passe doit être différent de l'actuel.", ""))
		return
	}
	hash, err := store.HashPassword(next)
	if err != nil {
		s.render(w, r, http.StatusUnprocessableEntity, "account", s.accountView(r, fmt.Sprintf("Mot de passe trop court : %d caractères au moins.", store.MinPasswordLen), ""))
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	err = s.audited(ctx, v.Name(), "user.password", "user:"+v.Name(), "changé par l'utilisateur", func() error {
		return us.SetPassword(ctx, v.Name(), hash)
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// Every other session of the account ends; this one goes on.
	if err := s.sessions.dropUser(ctx, v.Name()); err != nil {
		s.fail(w, r, err)
		return
	}
	u := v.User
	u.PasswordHash = hash
	sess := s.startSession(w, r, u, proof{})
	if sess == nil {
		return
	}
	s.sessions.setFlash(sess.id, &flash{Tone: "ok", Title: "Mot de passe changé. Tes autres sessions sont fermées."})
	http.Redirect(w, r, "/compte", http.StatusSeeOther)
}

// --- API tokens ---------------------------------------------------------------------------

type tokenRow struct {
	store.APIToken
	State string
	Tone  string
}

type tokensData struct {
	Tokens []tokenRow
	Scopes [][2]string
	Error  string
}

var scopeLabels = [][2]string{
	{store.ScopeBilling, "Facturation : lecture"},
	{store.ScopeBillingWrite, "Facturation : actions (suspendre, livre, import)"},
	{store.PermCustomers, "Clients et services seulement : lecture"},
	{store.Write(store.PermCustomers), "Clients et services seulement : suspendre, réactiver"},
	{store.PermFinance, "Comptabilité seulement : lecture"},
	{store.Write(store.PermFinance), "Comptabilité seulement : écritures, import"},
	{store.ScopeInfra, "Infra : lecture"},
	{store.ScopeInfraWrite, "Infra : actions (actualiser, action directe panel)"},
	{store.ScopeNetwork, "Réseau : lecture"},
	{store.PermStatus, "Page de statut et annonces : lecture"},
	{store.PermSLA, "Engagements de disponibilité (SLA) : lecture"},
	{store.PermIssues, "Anomalies : lecture"},
	{store.ScopeAudit, "Journal : lecture"},
	{store.PermExtensions, "Extensions : lecture. Pour interroger une extension, ajoute les droits de ce qu'elle lit"},
}

func (s *Server) tokensView(r *http.Request, problem string) (view, error) {
	_, snap, _ := s.loadInventory(r.Context())
	v := view{Title: "Jetons d'API", Nav: "tokens", Snapshot: snap}
	d := tokensData{Scopes: scopeLabels, Error: problem}
	ts, ok := s.Store.(store.TokenStore)
	if !ok {
		d.Error = "Le stockage configuré ne gère pas les jetons."
		v.Data = d
		return v, nil
	}
	list, err := ts.ListTokens(r.Context())
	if err != nil {
		return v, err
	}
	now := s.Now()
	for _, t := range list {
		row := tokenRow{APIToken: t, State: "Actif", Tone: "ok"}
		switch {
		case t.RevokedAt != nil:
			row.State, row.Tone = "Révoqué", "muted"
		case !t.Active(now):
			row.State, row.Tone = "Expiré", "muted"
		}
		d.Tokens = append(d.Tokens, row)
	}
	slices.SortFunc(d.Tokens, func(a, b tokenRow) int { return b.CreatedAt.Compare(a.CreatedAt) })
	v.Data = d
	return v, nil
}

func (s *Server) tokens(w http.ResponseWriter, r *http.Request) {
	v, err := s.tokensView(r, "")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "tokens", v)
}

func (s *Server) tokenCreate(w http.ResponseWriter, r *http.Request) {
	ts, ok := s.Store.(store.TokenStore)
	if !ok {
		s.fail(w, r, errors.New("no token store"))
		return
	}
	actor := viewerOf(r).Name()
	days, err := strconv.Atoi(firstNonEmpty(r.PostFormValue("days"), "0"))
	if err != nil || days < 0 || days > 3650 {
		s.tokenFormError(w, r, "Durée invalide : un nombre de jours entre 0 (jamais) et 3650.")
		return
	}
	secret, t, err := store.NewToken(strings.TrimSpace(r.PostFormValue("name")), r.PostForm["scope"], actor, s.Now(), time.Duration(days)*24*time.Hour)
	if err != nil {
		s.tokenFormError(w, r, "Jeton refusé : "+err.Error())
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	if err := s.audited(ctx, actor, "token.create", "token:"+t.ID, fmt.Sprintf("name=%s scopes=%s", t.Name, strings.Join(t.Scopes, ",")), func() error {
		return ts.CreateToken(ctx, t)
	}); err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: fmt.Sprintf("Jeton %s créé pour « %s ». Copie-le maintenant : il ne sera plus jamais affiché.", t.ID, t.Name), Secret: secret})
	http.Redirect(w, r, "/systeme/jetons", http.StatusSeeOther)
}

func (s *Server) tokenFormError(w http.ResponseWriter, r *http.Request, msg string) {
	v, err := s.tokensView(r, msg)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusUnprocessableEntity, "tokens", v)
}

func (s *Server) tokenRevoke(w http.ResponseWriter, r *http.Request) {
	ts, ok := s.Store.(store.TokenStore)
	if !ok {
		s.fail(w, r, errors.New("no token store"))
		return
	}
	id := r.PathValue("id")
	ctx, cancel := s.detached(r)
	defer cancel()
	err := s.audited(ctx, viewerOf(r).Name(), "token.revoke", "token:"+id, "", func() error {
		return ts.RevokeToken(ctx, id, s.Now().UTC())
	})
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Jeton " + id + " révoqué : il ne donne plus accès à l'API."})
	http.Redirect(w, r, "/systeme/jetons", http.StatusSeeOther)
}

// --- accounts -------------------------------------------------------------------------------

type userRow struct {
	store.User
	Labels   []string
	Self     bool
	External []string // providers linked to the account
}

type usersData struct {
	Users     []userRow
	Groups    []roleGroup
	JobLabels []string
	Access    []accessRow
	Error     string
	Name      string
	External  bool // external sign-in is in use
}

// roleGroup is a block of checkboxes in the account forms.
type roleGroup struct {
	Label string
	Roles []roleChoice
}

type roleChoice struct {
	roleInfo
	Checked bool
}

func roleGroups(held []string) []roleGroup {
	groups := []roleGroup{{Label: "Rôle dans l'équipe"}, {Label: "Ou une seule partie de Cairn"}}
	for _, ri := range roleInfos {
		g := &groups[1]
		if slices.Contains(store.JobRoles, ri.ID) {
			g = &groups[0]
		}
		g.Roles = append(g.Roles, roleChoice{ri, slices.Contains(held, ri.ID)})
	}
	return groups
}

func (s *Server) usersView(r *http.Request, problem, name string) (view, error) {
	_, snap, _ := s.loadInventory(r.Context())
	v := view{Title: "Équipe et rôles", Nav: "users", Snapshot: snap}
	us, ok := s.userStore()
	if !ok {
		v.Data = usersData{Error: "Le stockage configuré ne gère pas les comptes.", Groups: roleGroups(nil), JobLabels: roleNames(store.JobRoles), Access: accessTable(store.JobRoles)}
		return v, nil
	}
	list, err := us.ListUsers(r.Context())
	if err != nil {
		return v, err
	}
	me := viewerOf(r).Name()
	d := usersData{Groups: roleGroups(r.PostForm["role"]), JobLabels: roleNames(store.JobRoles), Access: accessTable(store.JobRoles), Error: problem, Name: name}
	d.External = s.Settings != nil && len(s.Settings.State().SignIn.Providers) > 0
	for _, u := range list {
		row := userRow{User: u, Labels: roleNames(u.Roles), Self: u.Name == me}
		for _, i := range u.Identities {
			row.External = append(row.External, s.issuerLabel(i.Issuer))
		}
		d.External = d.External || len(row.External) > 0
		d.Users = append(d.Users, row)
	}
	slices.SortFunc(d.Users, func(a, b userRow) int { return strings.Compare(a.Name, b.Name) })
	v.Data = d
	return v, nil
}

func (s *Server) users(w http.ResponseWriter, r *http.Request) {
	v, err := s.usersView(r, "", "")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "users", v)
}

func (s *Server) userCreate(w http.ResponseWriter, r *http.Request) {
	us, ok := s.userStore()
	if !ok {
		s.fail(w, r, errors.New("no user store"))
		return
	}
	actor := viewerOf(r).Name()
	name := r.PostFormValue("name")
	password := store.GeneratePassword()
	u, err := store.NewUser(name, password, r.PostForm["role"], actor, s.Now())
	if err != nil {
		msg := "Compte refusé : nom de 2 à 32 caractères (minuscules, chiffres, point, tiret, souligné) et au moins un rôle."
		v, verr := s.usersView(r, msg, name)
		if verr != nil {
			s.fail(w, r, verr)
			return
		}
		s.render(w, r, http.StatusUnprocessableEntity, "users", v)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	err = s.audited(ctx, actor, "user.create", "user:"+u.Name, "roles="+strings.Join(u.Roles, ","), func() error {
		return us.CreateUser(ctx, u)
	})
	if errors.Is(err, store.ErrUserExists) {
		v, verr := s.usersView(r, "Ce compte existe déjà.", name)
		if verr != nil {
			s.fail(w, r, verr)
			return
		}
		s.render(w, r, http.StatusConflict, "users", v)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: fmt.Sprintf("Compte « %s » créé. Mot de passe initial, affiché une seule fois : transmets-le, il pourra le changer dans Mon compte.", u.Name), Secret: password})
	http.Redirect(w, r, "/systeme/comptes", http.StatusSeeOther)
}

func (s *Server) userTarget(w http.ResponseWriter, r *http.Request) (store.UserStore, string, bool) {
	us, ok := s.userStore()
	if !ok {
		s.fail(w, r, errors.New("no user store"))
		return nil, "", false
	}
	name := r.PathValue("name")
	if _, err := us.UserByName(r.Context(), name); err != nil {
		s.notFound(w, r)
		return nil, "", false
	}
	if name == viewerOf(r).Name() {
		s.notify(r, &flash{Tone: "error", Title: "Pas sur ton propre compte : demande à un autre administrateur, ou utilise Mon compte."})
		http.Redirect(w, r, "/systeme/comptes", http.StatusSeeOther)
		return nil, "", false
	}
	return us, name, true
}

type userRolesData struct {
	Name   string
	Groups []roleGroup
	Error  string
}

func (s *Server) renderUserRoles(w http.ResponseWriter, r *http.Request, status int, d userRolesData) {
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, status, "user_roles", view{Title: "Changer le rôle", Nav: "users", Snapshot: snap,
		Crumbs: []crumb{{"Équipe et rôles", "/systeme/comptes"}}, Data: d})
}

func (s *Server) userRoles(w http.ResponseWriter, r *http.Request) {
	us, name, ok := s.userTarget(w, r)
	if !ok {
		return
	}
	u, err := us.UserByName(r.Context(), name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderUserRoles(w, r, http.StatusOK, userRolesData{Name: name, Groups: roleGroups(u.Roles)})
}

// userSetRoles applies at once: the roles are read again on every request.
// Nobody changes their own, so an administrator always remains.
func (s *Server) userSetRoles(w http.ResponseWriter, r *http.Request) {
	us, name, ok := s.userTarget(w, r)
	if !ok {
		return
	}
	roles, err := store.CheckRoles(r.PostForm["role"])
	if err != nil {
		s.renderUserRoles(w, r, http.StatusUnprocessableEntity, userRolesData{Name: name, Groups: roleGroups(r.PostForm["role"]), Error: "Choisis au moins un rôle."})
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	u, err := us.UserByName(ctx, name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	detail := "roles=" + strings.Join(u.Roles, ",") + " -> " + strings.Join(roles, ",")
	if err := s.audited(ctx, viewerOf(r).Name(), "user.roles", "user:"+name, detail, func() error {
		return us.SetRoles(ctx, name, roles)
	}); err != nil {
		s.fail(w, r, err)
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Rôles de « " + name + " » changés, avec effet immédiat."})
	http.Redirect(w, r, "/systeme/comptes", http.StatusSeeOther)
}

func (s *Server) userDisable(w http.ResponseWriter, r *http.Request) {
	us, name, ok := s.userTarget(w, r)
	if !ok {
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	if err := s.audited(ctx, viewerOf(r).Name(), "user.disable", "user:"+name, "", func() error {
		return us.DisableUser(ctx, name, s.Now().UTC())
	}); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.sessions.dropUser(ctx, name); err != nil {
		s.fail(w, r, err)
		return
	}
	f := &flash{Tone: "ok", Title: "Compte « " + name + " » désactivé : ses sessions sont fermées. Il reste dans l'historique."}
	if ts, ok := s.Store.(store.TokenStore); ok {
		list, err := ts.ListTokens(ctx)
		if err != nil {
			s.Logf("web: tokens: %v", err)
		}
		for _, t := range list {
			if t.CreatedBy == name && t.Active(s.Now()) {
				f.Tone = "warn"
				f.Lines = append(f.Lines, fmt.Sprintf("Le jeton d'API « %s » (%s) créé par ce compte reste valable : révoque-le dans Réglages › Jetons d'API s'il ne doit plus servir.", t.Name, t.ID))
			}
		}
	}
	s.notify(r, f)
	http.Redirect(w, r, "/systeme/comptes", http.StatusSeeOther)
}

func (s *Server) userReset(w http.ResponseWriter, r *http.Request) {
	us, name, ok := s.userTarget(w, r)
	if !ok {
		return
	}
	password := store.GeneratePassword()
	hash, err := store.HashPassword(password)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	if err := s.audited(ctx, viewerOf(r).Name(), "user.password", "user:"+name, "réinitialisé par un administrateur", func() error {
		return us.SetPassword(ctx, name, hash)
	}); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.sessions.dropUser(ctx, name); err != nil { // over anyway: their stamp is the old password
		s.Logf("web: sessions: %v", err)
	}
	f := &flash{Tone: "ok", Title: "Nouveau mot de passe de « " + name + " », affiché une seule fois :", Secret: password}
	if u, err := us.UserByName(ctx, name); err == nil && len(u.Identities) > 0 {
		f.Lines = []string{"Sa connexion externe reste liée. Si le compte a pu être volé, retire-la aussi."}
	}
	s.notify(r, f)
	http.Redirect(w, r, "/systeme/comptes", http.StatusSeeOther)
}
