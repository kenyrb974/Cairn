package web

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/extension/sandbox"
	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Extensions: installing, approving and watching them, and the pages and
// blocks they describe. Cairn draws those itself: nothing an extension
// says is HTML, and an account only sees the pages of an extension when it
// may read everything that extension reads.

const extensionsPath = "/systeme/extensions"

func (s *Server) extensionRoutes(mux *http.ServeMux) {
	const p = store.PermExtensions
	read := func(h http.HandlerFunc) http.HandlerFunc { return s.space(p, s.withExtensions(h)) }
	write := func(h http.HandlerFunc) http.HandlerFunc { return s.writer(p, s.withExtensions(h)) }
	mux.HandleFunc("GET "+extensionsPath, read(s.extensions))
	mux.HandleFunc("POST "+extensionsPath, s.slowUpload(p, s.writerUpTo(extension.MaxArchive+maxFormBytes, p, s.withExtensions(s.extensionInstall))))
	mux.HandleFunc("POST "+extensionsPath+"/mises-a-jour", write(s.extensionUpdates))
	s.catalogueRoutes(mux)
	mux.HandleFunc("GET "+extensionsPath+"/{id}", read(s.extensionPage))
	mux.HandleFunc("GET "+extensionsPath+"/{id}/approuver", write(s.extensionApproval))
	mux.HandleFunc("POST "+extensionsPath+"/{id}/{op}", write(s.extensionAct))

	mux.HandleFunc("GET /extensions/{id}", s.extensionScreen)
	mux.HandleFunc("GET /extensions/{id}/{path...}", s.extensionScreen)
	// Any account passes the guard: extensionForm then asks for the rights.
	mux.HandleFunc("POST /extensions/{id}", s.writer("", s.extensionForm))
	mux.HandleFunc("POST /extensions/{id}/{path...}", s.writer("", s.extensionForm))
}

func (s *Server) withExtensions(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Extensions == nil {
			_, snap, _ := s.loadInventory(r.Context())
			s.render(w, r, http.StatusOK, "error", view{Title: "Extensions", Nav: "extensions", Snapshot: snap, Data: errorData{
				Message: "Cette console ne gère pas les extensions : elle a été lancée sans configuration."}})
			return
		}
		h(w, r)
	}
}

// slowUpload gives an administrator the time to send an archive over a
// slow line; for anyone else the short limit of the server stays.
func (s *Server) slowUpload(perm string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if viewerOf(r).CanWrite(perm) {
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(3 * time.Minute))
		}
		h(w, r)
	}
}

// --- list ------------------------------------------------------------------------

type extensionRow struct {
	store.Extension
	Manifest *extension.Manifest
	Status   store.ExtensionStatus
	Alive    bool
	State    string // label
	Tone     string
	Update   *extension.Release // newer version on GitHub
	Checked  string             // why nobody knows whether there is one
}

type extensionsData struct {
	Rows  []extensionRow
	Error string
	Repo  string
	List  bool // the page of the catalogues exists
}

// extUpdates remembers the last answers of GitHub, until Cairn stops.
type extUpdates struct {
	mu sync.Mutex
	m  map[string]extUpdate
}

type extUpdate struct {
	from string // updateKey when asked
	rel  *extension.Release
	err  string
}

// updateKey changes when what was found is no longer an update.
func updateKey(e store.Extension) string { return cmp.Or(e.Pending, e.Version) + " " + e.Channel }

func (u *extUpdates) set(id string, x extUpdate) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.m == nil {
		u.m = map[string]extUpdate{}
	}
	u.m[id] = x
}

func (u *extUpdates) of(e store.Extension) extUpdate {
	u.mu.Lock()
	defer u.mu.Unlock()
	if x := u.m[e.ID]; x.from == updateKey(e) {
		return x
	}
	return extUpdate{}
}

func extensionTone(state string) string {
	switch state {
	case extension.StateRunning:
		return "ok"
	case extension.StateFailed, extension.StateIncompatible:
		return "bad"
	case extension.StateInstalled, extension.StateStarting, extension.StateStopping, extension.StateUpdating, extension.StateWaiting:
		return "warn"
	}
	return "muted"
}

func (s *Server) extensionRow(e store.Extension, st store.ExtensionStatus, lang string) (extensionRow, error) {
	m, err := extension.ManifestOf(e, e.Version)
	if err != nil {
		return extensionRow{}, err
	}
	now := time.Now() // like the supervisor, not the clock of the demo
	state := extension.StateOf(e, st, now)
	up := s.extUpdates.of(e)
	return extensionRow{Extension: e, Manifest: m.In(lang), Status: st, Alive: extension.Alive(st, now), State: extension.StateLabel(state),
		Tone: extensionTone(state), Update: up.rel, Checked: up.err}, nil
}

// extensionRows lists the installed extensions, with their texts in a
// language ("": as written).
func (s *Server) extensionRows(ctx context.Context, lang string) ([]extensionRow, error) {
	if s.Extensions == nil {
		return nil, nil
	}
	list, err := s.Extensions.Store.Extensions(ctx)
	if err != nil {
		return nil, err
	}
	sts, err := s.Extensions.Store.ExtensionStatuses(ctx)
	if err != nil {
		return nil, err
	}
	var out []extensionRow
	for _, e := range list {
		row, err := s.extensionRow(e, sts[e.ID], lang)
		if err != nil {
			s.Logf("web: extension %s: %v", e.ID, err)
			continue
		}
		out = append(out, row)
	}
	return out, nil
}

func (s *Server) extensions(w http.ResponseWriter, r *http.Request) {
	s.showExtensions(w, r, http.StatusOK, "", "")
}

func (s *Server) showExtensions(w http.ResponseWriter, r *http.Request, status int, repo, problem string) {
	rows, err := s.extensionRows(r.Context(), s.langOf(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, status, "extensions", view{Title: "Extensions", Nav: "extensions", Snapshot: snap, Back: extensionsPath,
		Data: extensionsData{Rows: rows, Error: problem, Repo: repo, List: s.Settings != nil}})
}

func (s *Server) github() *extension.GitHub {
	if s.GitHub != nil {
		return s.GitHub
	}
	g := &extension.GitHub{}
	if s.Settings != nil {
		g.Token = s.Settings.State().GitHubToken
	}
	return g
}

func (s *Server) extensionInstall(w http.ResponseWriter, r *http.Request) {
	repoText := strings.TrimSpace(r.PostFormValue("repo"))
	refuse := func(problem string) {
		s.showExtensions(w, r, http.StatusUnprocessableEntity, repoText, problem)
	}
	unsigned := r.PostFormValue("unsigned") == "1"
	actor := viewerOf(r).Name()
	ctx, cancel := s.detached(r)
	defer cancel()
	var in *extension.Installed
	file, head, err := r.FormFile("archive")
	switch {
	case err == nil:
		defer file.Close()
		o := extension.Offer{Archive: file, Source: "fichier " + head.Filename, AllowUnsigned: unsigned, SHA256: strings.TrimSpace(r.PostFormValue("sha256"))}
		if sig, _, serr := r.FormFile("signature"); serr == nil {
			o.Signature, serr = io.ReadAll(io.LimitReader(sig, 4097))
			sig.Close()
			if serr != nil {
				refuse("Signature illisible.")
				return
			}
		}
		in, err = s.Extensions.Install(ctx, actor, o)
	case repoText != "":
		repo, tag, ok := extension.ParseGitHub(repoText)
		if !ok {
			refuse("Dépôt GitHub attendu sous la forme propriétaire/dépôt, ou son adresse complète.")
			return
		}
		in, err = s.Extensions.InstallGitHub(ctx, s.github(), actor, repo, tag, "", unsigned)
	default:
		refuse("Choisis une archive, ou indique un dépôt GitHub.")
		return
	}
	if err != nil {
		refuse(extensionError(err))
		return
	}
	s.installed(w, r, in)
}

func extensionError(err error) string {
	if errors.Is(err, extension.ErrUnsigned) {
		return "Cette extension n'est pas signée : rien ne prouve qui l'a faite. Si tu fais confiance à cette archive, coche « Accepter sans signature »."
	}
	return "Rien n'a été fait : " + err.Error()
}

// installed sends to the next step after an installation or an update.
func (s *Server) installed(w http.ResponseWriter, r *http.Request, in *extension.Installed) {
	m, x := in.Manifest, in.Extension
	to := extensionsPath + "/" + m.ID
	switch {
	case len(in.NewPermissions) > 0:
		s.notify(r, &flash{Tone: "warn", Title: "La mise à jour demande plus de permissions qu'avant : elle attend ton accord. L'ancienne version continue."})
		to += "/approuver"
	case x.GrantedAt.IsZero():
		s.notify(r, &flash{Tone: "ok", Title: "Extension installée. Elle ne tourne pas encore : lis ce qu'elle demande."})
		to += "/approuver"
	case x.Enabled:
		s.notify(r, &flash{Tone: "ok", Title: "Mise à jour installée. Si elle ne marche pas, Cairn revient seul à la version d'avant."})
	default:
		s.notify(r, &flash{Tone: "ok", Title: "Mise à jour installée. L'extension reste désactivée."})
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func (s *Server) extensionUpdates(w http.ResponseWriter, r *http.Request) {
	list, err := s.Extensions.Store.Extensions(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	found := 0
	for _, e := range list {
		x := extUpdate{from: updateKey(e)}
		if x.rel, err = s.github().Newer(ctx, e); err != nil {
			x.err = err.Error()
		}
		if x.rel != nil {
			found++
		}
		s.extUpdates.set(e.ID, x)
	}
	f := &flash{Tone: "ok", Title: "Aucune mise à jour trouvée."}
	if found > 0 {
		f.Title = fmt.Sprintf("%d mise(s) à jour disponible(s).", found)
	}
	s.notify(r, f)
	http.Redirect(w, r, extensionsPath, http.StatusSeeOther)
}

// --- one extension -----------------------------------------------------------------

type permissionRow struct {
	extension.PermInfo
	New bool
}

type settingRow struct {
	extension.ConfigField
	Value string // never a secret
	Set   bool
}

type hookRow struct {
	extension.HookDecl
	Open bool // it has an address
}

type rightRole struct {
	roleInfo
	Checked bool
}

type rightRow struct {
	extension.RightDecl
	Roles []rightRole // administrators left out: they hold every right
}

type extensionData struct {
	extensionRow
	Permissions []permissionRow
	Hosts       []string // labels of the settings that open an address
	Settings    []settingRow
	Secrets     []extension.Secret // kept, whatever the version that asked
	Package     store.ExtensionPackage
	Fingerprint string
	Confined    bool
	MemoryMax   int64
	CPUMax      int
	Logs        []string
	UsedBy      []string
	Hooks       []hookRow
	Rights      []rightRow
	Automatic   []autoRow // actions that can do without a person
	AutoPerHour int
	Private     bool // it may show private addresses
	AutoMax     int
	Repo        string // where its updates are published
	DataCopy    bool   // a rollback can restore the data
	Waiting     int    // events not delivered yet
	Failed      []store.ExtensionEvent
	Error       string
	// Approval only: the version to approve and exactly what it asks for.
	Approve string
	Asked   []string
}

func (s *Server) extensionData(ctx context.Context, id, lang string) (*extensionData, error) {
	rows, err := s.extensionRows(ctx, lang)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(rows, func(x extensionRow) bool { return x.ID == id })
	if i < 0 {
		return nil, store.ErrNotFound
	}
	d := &extensionData{extensionRow: rows[i]}
	m := d.Manifest
	d.Package, _ = extension.Package(d.Extension, d.Version)
	d.Fingerprint = extension.KeyFingerprint(d.Package.SignedBy)
	d.Confined = d.Status.Confinement == string(sandbox.Confined)
	d.MemoryMax, d.CPUMax = m.MemoryBytes(), m.CPUPercent()
	d.DataCopy = d.Previous != "" && s.Extensions.HasDataCopy(d.Extension)
	d.Repo = extension.RepoOf(d.Extension)
	d.ask(m, nil)
	for _, x := range m.Webhooks {
		d.Hooks = append(d.Hooks, hookRow{x, d.Extension.Hooks[x.Name] != ""})
	}
	for _, x := range m.Rights {
		row := rightRow{RightDecl: x}
		for _, ri := range roleInfos {
			if ri.ID != store.RoleAdmin {
				row.Roles = append(row.Roles, rightRole{ri, slices.Contains(d.Extension.Rights[x.Name], ri.ID)})
			}
		}
		d.Rights = append(d.Rights, row)
	}
	for _, x := range extension.Automatic(d.Extension) {
		d.Automatic = append(d.Automatic, autoRow{x[0], x[1], slices.Contains(d.Extension.Auto, x[0])})
	}
	d.AutoPerHour, d.AutoMax = cmp.Or(d.Extension.AutoPerHour, extension.DefaultAutoPerHour), extension.MaxAutoPerHour
	d.Private = extension.MayShowPrivate(d.Extension)
	settings := m
	if d.Pending != "" {
		if settings, err = extension.ManifestOf(d.Extension, d.Pending); err != nil {
			return nil, err
		}
	}
	for _, f := range settings.In(lang).Config {
		row := settingRow{ConfigField: f, Set: d.Config[f.Key] != ""}
		if f.Type != "secret" {
			row.Value = cmp.Or(d.Config[f.Key], f.Default)
		}
		d.Settings = append(d.Settings, row)
	}
	d.Secrets = extension.Secrets(d.Extension)
	for i, x := range d.Secrets { // in the language of the page
		if j := slices.IndexFunc(d.Settings, func(f settingRow) bool { return f.Key == x.Key }); j >= 0 {
			d.Secrets[i].Label = d.Settings[j].Label
		}
	}
	if d.Waiting, err = s.Extensions.Store.CountEvents(ctx, id, store.EventWaiting); err != nil {
		return nil, err
	}
	if d.Failed, err = s.Extensions.Store.ExtensionEvents(ctx, id, store.EventFailed, 50); err != nil {
		return nil, err
	}
	for _, x := range rows {
		if x.Manifest.Requires(id) {
			d.UsedBy = append(d.UsedBy, x.ID)
		}
	}
	return d, nil
}

type autoRow struct {
	Name, Label string
	On          bool
}

func (d *extensionData) ask(m *extension.Manifest, had []string) {
	d.Permissions, d.Hosts = nil, nil
	for _, p := range m.Permissions {
		d.Permissions = append(d.Permissions, permissionRow{extension.DescribePermission(p), had != nil && !slices.Contains(had, p)})
	}
	for _, f := range m.Config {
		if f.Type == "url" {
			d.Hosts = append(d.Hosts, f.Label)
		}
	}
}

func (s *Server) loadExtension(w http.ResponseWriter, r *http.Request) *extensionData {
	d, err := s.extensionData(r.Context(), r.PathValue("id"), s.langOf(r))
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return nil
	}
	if err != nil {
		s.fail(w, r, err)
		return nil
	}
	return d
}

func (s *Server) renderExtension(w http.ResponseWriter, r *http.Request, status int, page string, d *extensionData) {
	_, snap, _ := s.loadInventory(r.Context())
	v := view{Title: d.Manifest.Name, Nav: "extensions", Snapshot: snap, Back: extensionsPath + "/" + d.ID, Crumbs: []crumb{{"Extensions", extensionsPath}}, Data: d}
	if page == "extension_approve" {
		v.Title, v.Back = "Approuver une extension", v.Back+"/approuver"
	}
	s.render(w, r, status, page, v)
}

func (s *Server) extensionPage(w http.ResponseWriter, r *http.Request) {
	s.showExtension(w, r, http.StatusOK, "")
}

func (s *Server) showExtension(w http.ResponseWriter, r *http.Request, status int, problem string) {
	d := s.loadExtension(w, r)
	if d == nil {
		return
	}
	d.Error = problem
	var err error
	if d.Logs, err = extension.ReadLog(s.Extensions.Dir, d.ID, 200); err != nil {
		s.Logf("web: extension %s: %v", d.ID, err)
	}
	s.renderExtension(w, r, status, "extension", d)
}

func (s *Server) extensionApproval(w http.ResponseWriter, r *http.Request) {
	s.showApproval(w, r, http.StatusOK, "")
}

func (s *Server) showApproval(w http.ResponseWriter, r *http.Request, status int, problem string) {
	d := s.loadExtension(w, r)
	if d == nil {
		return
	}
	if d.Pending == "" && !d.GrantedAt.IsZero() && d.RevokedAt == nil && status == http.StatusOK {
		http.Redirect(w, r, extensionsPath+"/"+d.ID, http.StatusSeeOther) // nothing to approve
		return
	}
	d.Error, d.Approve = problem, d.Version
	if d.Pending != "" {
		m, err := extension.ManifestOf(d.Extension, d.Pending)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		d.Approve, d.Manifest = d.Pending, m.In(s.langOf(r))
		d.Package, _ = extension.Package(d.Extension, d.Pending)
		d.Fingerprint = extension.KeyFingerprint(d.Package.SignedBy)
		d.ask(d.Manifest, d.Granted)
	}
	d.Asked = d.Manifest.Permissions
	s.renderExtension(w, r, status, "extension_approve", d)
}

func (s *Server) extensionAct(w http.ResponseWriter, r *http.Request) {
	id, op := r.PathValue("id"), r.PathValue("op")
	ctx, cancel := s.detached(r)
	defer cancel()
	actor, a := viewerOf(r).Name(), s.Extensions
	e, err := a.Store.ExtensionByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	done := ""
	to := extensionsPath + "/" + e.ID
	switch op {
	case "approuver":
		if err := a.Enable(ctx, actor, id, r.PostFormValue("version"), r.PostForm["permission"]); err != nil {
			s.showApproval(w, r, http.StatusUnprocessableEntity, extensionError(err))
			return
		}
		done = "Permissions approuvées : l'extension démarre."
	case "activer": // approved before, nothing new to read
		m, merr := extension.ManifestOf(e, e.Version)
		if merr != nil || e.GrantedAt.IsZero() || e.Pending != "" || e.RevokedAt != nil || len(extension.Missing(m.Permissions, e.Granted)) > 0 {
			http.Redirect(w, r, to+"/approuver", http.StatusSeeOther)
			return
		}
		err, done = a.Enable(ctx, actor, id, e.Version, m.Permissions), "Extension activée."
	case "desactiver":
		err, done = a.Disable(ctx, actor, id), "Extension désactivée. Ses réglages et ses données restent."
	case "redemarrer":
		err, done = a.Restart(ctx, actor, id), "Redémarrage demandé."
	case "revoquer":
		err, done = a.Revoke(ctx, actor, id), "Accès révoqué : l'extension ne peut plus rien lire et s'arrête."
	case "revenir":
		err, done = a.Rollback(ctx, actor, id, r.PostFormValue("donnees") == "1"), "Retour à la version précédente."
	case "mettre-a-jour":
		var in *extension.Installed
		rel := s.extUpdates.of(e).rel
		if rel == nil {
			err = errors.New("cherche d'abord les mises à jour")
			break
		}
		if in, err = a.InstallGitHub(ctx, s.github(), actor, rel.Repo, rel.Tag, id, r.PostFormValue("unsigned") == "1"); err == nil {
			s.installed(w, r, in)
			return
		}
	case "reglages":
		m, merr := extension.ManifestOf(e, cmp.Or(e.Pending, e.Version))
		if merr != nil {
			s.fail(w, r, merr)
			return
		}
		values := map[string]string{}
		for _, f := range m.Config {
			v := r.PostFormValue("reglage." + f.Key)
			if f.Type == "bool" && v == "" {
				v = "false" // a box left empty sends nothing
			}
			values[f.Key] = v
		}
		err, done = a.Configure(ctx, actor, id, values), "Réglages enregistrés."
	case "canal":
		channel := r.PostFormValue("canal")
		if channel == "stable" {
			channel = extension.ChannelStable
		}
		err, done, to = a.SetChannel(ctx, actor, id, channel), "Canal enregistré. Cherche les mises à jour pour voir ce qu'il propose.", to+"#canal"
	case "effacer-secret":
		err, done, to = a.ForgetSecret(ctx, actor, id, r.PostFormValue("nom")), "Secret effacé.", to+"#secrets"
	case "droits":
		roles := map[string][]string{}
		for _, v := range r.PostForm["droit"] {
			name, role, _ := strings.Cut(v, ":")
			roles[name] = append(roles[name], role)
		}
		err, done = a.SetRights(ctx, actor, id, roles), "Droits de l'équipe enregistrés."
	case "actions":
		n, nerr := strconv.Atoi(r.PostFormValue("par_heure"))
		if nerr != nil {
			n = 0
		}
		err, done = a.SetAuto(ctx, actor, id, r.PostForm["action"], n), "Actions sans approbation enregistrées."
	case "plages":
		err, done, to = a.SetNetworks(ctx, actor, id, strings.Fields(strings.ReplaceAll(r.PostFormValue("plages"), ",", " "))), "Plages d'adresses enregistrées.", to+"#plages"
	case "adresse":
		name := r.PostFormValue("nom")
		token, herr := a.NewHook(ctx, actor, id, name)
		if herr != nil {
			err = herr
			break
		}
		scheme := "http"
		if s.secure(r) {
			scheme = "https"
		}
		s.notify(r, &flash{Tone: "ok", Title: "Adresse créée. Copie-la maintenant dans l'autre logiciel : elle ne sera plus jamais affichée.",
			Secret: scheme + "://" + r.Host + mountOf(r) + "/hooks/" + id + "/" + name + "/" + token})
		http.Redirect(w, r, to+"#adresses", http.StatusSeeOther)
		return
	case "fermer-adresse":
		err, done = a.RemoveHook(ctx, actor, id, r.PostFormValue("nom")), "Adresse fermée : ce qui y arrive est refusé."
	case "renvoyer":
		_, err = a.RetryEvents(ctx, actor, id, r.PostFormValue("evenement"))
		done, to = "Renvoi demandé. L'extension le reçoit dès qu'elle tourne.", to+"#evenements"
	case "oublier":
		_, err = a.DropEvents(ctx, actor, id, r.PostFormValue("evenement"))
		done, to = "Oublié : l'extension ne le recevra pas.", to+"#evenements"
	case "desinstaller":
		if strings.TrimSpace(r.PostFormValue("confirm")) != id {
			err = errors.New("retape l'identifiant de l'extension pour confirmer")
			break
		}
		err, done, to = a.Uninstall(ctx, actor, id), "Extension désinstallée, avec ses réglages et ses données.", extensionsPath
	default:
		s.notFound(w, r)
		return
	}
	if err != nil {
		s.showExtension(w, r, http.StatusUnprocessableEntity, extensionError(err))
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: done})
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// --- pages and blocks of the extensions ----------------------------------------------

// screens lists what the running extensions show to this account.
func (s *Server) screens(v *viewer, lang string) []extension.Screen {
	if s.Running == nil || v == nil {
		return nil
	}
	return slices.DeleteFunc(s.Running.Screens(lang), func(sc extension.Screen) bool {
		return slices.ContainsFunc(sc.Needs, func(p string) bool { return !v.CanRead(p) })
	})
}

func (s *Server) extensionNav(v *viewer, lang string) []navItem {
	var out []navItem
	for _, sc := range s.screens(v, lang) {
		if sc.Menu == "" {
			continue
		}
		out = append(out, navItem{Key: "ext:" + sc.ID, URL: "/extensions/" + sc.ID, Icon: "plug", Label: sc.Menu, Desc: sc.Name})
		held := v.rightsIn(sc)
		for _, p := range sc.Pages {
			if p.Under != "" || !sc.Opens(p.Path, held) {
				continue
			}
			out = append(out, navItem{Key: "ext:" + sc.ID + "/" + p.Path, URL: "/extensions/" + sc.ID + "/" + p.Path, Icon: "plug", Label: p.Label, Desc: sc.Name})
		}
	}
	return out
}

type extensionScreenData struct {
	ID, Name string
	View     *protocol.View
	Error    string
	// Forms: where they are sent, "" when this account may only look.
	FormURL string
	// Acts: it may also send those that ask for no right of the extension.
	Acts   bool
	CSRF   string
	Errors map[string]string // form.field

	Tabs   []extensionTab
	Path   string     // the page that is open
	At     url.Values // the query of the address
	Page   bool       // not a block of the dashboard
	Jobs   map[string]*jobRow
	Moving bool // one of them is not over
	Typing bool // the page has something to type in
}

type extensionTab struct {
	URL, Label string
	Open       bool
}

type extensionFormData struct {
	Form      *protocol.Form
	URL, CSRF string
	Errors    map[string]string
}

// screenOf finds the page of an extension among those the viewer may see.
// It answers the request itself when there is none.
func (s *Server) screenOf(w http.ResponseWriter, r *http.Request) (extension.Screen, bool) {
	id := r.PathValue("id")
	for _, sc := range s.screens(viewerOf(r), s.langOf(r)) {
		if sc.ID == id && sc.Menu != "" && sc.Opens(strings.Trim(r.PathValue("path"), "/"), viewerOf(r).rightsIn(sc)) {
			return sc, true
		}
	}
	// Same answer whether it does not exist, is off or may not be seen.
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, http.StatusNotFound, "error", view{Title: "Page introuvable", Snapshot: snap, Data: errorData{
		Message: "Aucune extension en marche n'affiche cette page, ou ton rôle ne permet pas de la voir."}})
	return extension.Screen{}, false
}

// maySend: sending a form is acting, so reading the areas of the extension
// is not enough, except for those where there is nothing to act on.
func maySend(v *viewer, sc extension.Screen) bool {
	if v == nil || v.Anonymous {
		return false
	}
	return !slices.ContainsFunc(sc.Needs, func(p string) bool {
		return !v.CanWrite(p) && !slices.Contains(readOnlyAreas, p)
	})
}

// rightsIn lists the rights an account holds inside an extension. Without
// an account, there is no role, hence no right.
func (v *viewer) rightsIn(sc extension.Screen) []string {
	if v == nil || v.Anonymous {
		return []string{}
	}
	return sc.Held(v.User.Roles)
}

func (s *Server) pageParams(r *http.Request, sc extension.Screen) protocol.PageParams {
	return protocol.PageParams{Rights: viewerOf(r).rightsIn(sc), Path: strings.Trim(r.PathValue("path"), "/"), Query: firstValues(ownQuery(r.URL.Query())), Lang: s.langOf(r)}
}

func (s *Server) extensionScreen(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.screenOf(w, r)
	if !ok {
		return
	}
	v, err := s.Running.Page(r.Context(), sc.ID, s.pageParams(r, sc))
	s.showScreen(w, r, sc, http.StatusOK, extensionScreenData{View: v}, err)
}

func (s *Server) showScreen(w http.ResponseWriter, r *http.Request, sc extension.Screen, status int, d extensionScreenData, err error) {
	d.ID, d.Name = sc.ID, sc.Name
	title := sc.Menu
	var pe *protocol.Error
	switch {
	case errors.As(err, &pe) && pe.Code == protocol.CodeNotFound:
		status, d.Error = http.StatusNotFound, "Cette page de l'extension n'existe pas."
	case err != nil:
		s.Logf("web: extension %s: %v", sc.ID, err)
		status, d.Error = http.StatusBadGateway, "L'extension n'a pas pu afficher cette page. Le reste de Cairn n'est pas touché."
	default:
		title = cmp.Or(d.View.Title, title)
		d.Path, d.At, d.Page = strings.Trim(r.PathValue("path"), "/"), r.URL.Query(), true
		s.extJobs(&d, s.jobReader(r.Context()), viewerOf(r), s.langOf(r))
		if d.Moving && !d.Typing && r.Method == http.MethodGet {
			w.Header().Set("Refresh", "3")
		}
		if who := viewerOf(r); who.CanWrite("") {
			d.FormURL, d.CSRF, d.Acts = r.URL.RequestURI(), who.CSRF, maySend(who, sc)
		}
	}
	nav, path := "ext:"+sc.ID, strings.Trim(r.PathValue("path"), "/")
	entry, tabs := sc.Tabs(path, viewerOf(r).rightsIn(sc))
	if entry != "" {
		nav += "/" + entry
	}
	open := entry // the page at path, or the one it is below
	for _, t := range tabs {
		if t.Path != "" && len(t.Path) > len(open) && (path == t.Path || strings.HasPrefix(path, t.Path+"/")) || t.Path == path {
			open = t.Path
		}
	}
	for _, t := range tabs {
		d.Tabs = append(d.Tabs, extensionTab{URL: strings.TrimSuffix("/extensions/"+sc.ID+"/"+t.Path, "/"), Label: t.Label, Open: t.Path == open})
	}
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, status, "extension_screen", view{Title: title, Nav: nav, Snapshot: snap, Back: r.URL.Path, Data: d})
}

const fieldPrefix = "champ." // apart from csrf and formulaire

// extensionForm receives a form of a page. The page is drawn again to know
// its fields: what the browser says of them is not trusted.
func (s *Server) extensionForm(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.screenOf(w, r)
	if !ok {
		return
	}
	who := viewerOf(r)
	p := s.pageParams(r, sc)
	v, err := s.Running.Page(r.Context(), sc.ID, p)
	if err != nil {
		s.showScreen(w, r, sc, http.StatusOK, extensionScreenData{}, err)
		return
	}
	f := extension.FormOf(v, r.PostFormValue("formulaire"))
	if f == nil {
		s.notify(r, &flash{Tone: "warn", Title: "Ce formulaire a changé entre-temps : recommence."})
		http.Redirect(w, r, r.URL.RequestURI(), http.StatusSeeOther)
		return
	}
	// A right given by an administrator is enough: it was given for this.
	if f.Right == "" && !maySend(who, sc) {
		i := slices.IndexFunc(sc.Needs, func(p string) bool { return !who.CanWrite(p) && !slices.Contains(readOnlyAreas, p) })
		s.forbidden(w, r, store.Write(sc.Needs[i]))
		return
	}
	again := func(status int, problems map[string]string) {
		d := extensionScreenData{View: v, Errors: map[string]string{}}
		for name, text := range problems {
			d.Errors[f.Name+"."+name] = text
		}
		s.showScreen(w, r, sc, status, d, nil)
	}
	values, problems := extension.ReadForm(f, func(name string) string { return r.PostFormValue(fieldPrefix + name) })
	if f.Confirm != "" && r.PostFormValue("confirmation") == "" {
		problems[""] = "Coche cette case pour confirmer."
	}
	if len(problems) > 0 {
		again(http.StatusUnprocessableEntity, problems)
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	var res *protocol.FormResult
	var failure error
	// The names, never what was typed.
	err = s.audited(ctx, who.Name(), "extension.form", sc.ID, p.Path+" "+f.Name, func() error {
		res, failure = s.Running.Submit(ctx, sc.ID, f, protocol.FormParams{Path: p.Path, Query: p.Query, Lang: p.Lang, Form: f.Name, Values: values, Rights: p.Rights})
		return failure
	})
	switch {
	case failure != nil:
		s.Logf("web: extension %s: form %s: %v", sc.ID, f.Name, failure)
		s.notify(r, &flash{Tone: "error", Title: "L'extension n'a pas confirmé cet envoi. Vérifie sur sa page avant de recommencer."})
		http.Redirect(w, r, r.URL.RequestURI(), http.StatusSeeOther)
		return
	case err != nil:
		s.fail(w, r, err)
		return
	case len(res.Errors) > 0:
		again(http.StatusUnprocessableEntity, res.Errors)
		return
	}
	if res.Message != "" {
		s.notify(r, &flash{Tone: cmp.Or(res.Tone, "ok"), Title: sc.Name + " : " + res.Message})
	}
	to := r.URL.RequestURI()
	if res.Path != nil {
		to = "/extensions/" + url.PathEscape(sc.ID)
		if *res.Path != "" {
			to += "/" + *res.Path // checked like a link
		}
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func firstValues(q url.Values) map[string]string {
	out := map[string]string{}
	for k, v := range q {
		if len(out) < 20 && len(v) > 0 {
			out[k] = v[0]
		}
	}
	return out
}

type extensionWidget struct {
	extensionScreenData
	Title string
	Page  bool
}

// Screen is what the template "extView" and its functions take: they refuse an
// extensionWidget, and Page there means "not a block".
func (w extensionWidget) Screen() extensionScreenData { return w.extensionScreenData }

// widgets asks every extension at once for its blocks on a page: one that is
// slow or broken only leaves its own block empty. target is the reference of
// what the page is about.
func (s *Server) widgets(r *http.Request, on, target string) []extensionWidget {
	var out []extensionWidget
	var asked []protocol.PageParams
	for _, sc := range s.screens(viewerOf(r), s.langOf(r)) {
		held := viewerOf(r).rightsIn(sc)
		all := sc.Widgets
		if sc.Widget != "" {
			all = append([]extension.WidgetDecl{{Label: sc.Widget, On: extension.OnDashboard}}, all...)
		}
		for _, x := range all {
			if x.On != on || x.Right != "" && !slices.Contains(held, x.Right) {
				continue
			}
			out = append(out, extensionWidget{extensionScreenData: extensionScreenData{ID: sc.ID, Name: sc.Name}, Title: x.Label, Page: sc.Menu != ""})
			asked = append(asked, protocol.PageParams{Rights: held, Query: map[string]string{}, Lang: s.langOf(r), Widget: x.Name, Target: target})
		}
	}
	if len(out) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i := range out {
		wg.Go(func() {
			v, err := s.Running.Widget(ctx, out[i].ID, asked[i])
			if err != nil {
				s.Logf("web: extension %s: %v", out[i].ID, err)
				out[i].Error = "Ce bloc n'a pas répondu à temps."
				return
			}
			out[i].View = v
			s.extJobs(&out[i].extensionScreenData, s.jobReader(ctx), viewerOf(r), s.langOf(r))
		})
	}
	wg.Wait()
	return out
}

// --- API --------------------------------------------------------------------------------

type extensionOut struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Pending     string   `json:"pending,omitempty"`
	Author      string   `json:"author"`
	State       string   `json:"state"`
	Detail      string   `json:"detail,omitempty"`
	Permissions []string `json:"permissions"`
	MemoryBytes int64    `json:"memory_bytes"`
	CPUPercent  float64  `json:"cpu_percent"`
}

func (row extensionRow) out() extensionOut {
	return extensionOut{ID: row.ID, Name: row.Manifest.Name, Version: row.Version, Pending: row.Pending, Author: row.Manifest.Author,
		State: extension.StateOf(row.Extension, row.Status, time.Now()), Detail: row.Status.Detail,
		Permissions: nonNil(row.Granted), MemoryBytes: row.Status.MemoryBytes, CPUPercent: row.Status.CPUPercent}
}

func (s *Server) apiExtensions(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	rows, err := s.extensionRows(r.Context(), "")
	if err != nil {
		s.Logf("api: extensions: %v", err)
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "extensions indisponibles")
		return
	}
	pageOf(w, r, mapSlice(rows, extensionRow.out))
}

func (s *Server) apiExtension(w http.ResponseWriter, r *http.Request, _ *apiCall) {
	rows, err := s.extensionRows(r.Context(), "")
	if err != nil {
		s.Logf("api: extensions: %v", err)
		apiFail(w, r, http.StatusServiceUnavailable, "unavailable", "extensions indisponibles")
		return
	}
	i := slices.IndexFunc(rows, func(x extensionRow) bool { return x.ID == r.PathValue("ref") })
	if i < 0 {
		apiFail(w, r, http.StatusNotFound, "not_found", "extension inconnue")
		return
	}
	writeAPI(w, r, http.StatusOK, rows[i].out())
}

func (s *Server) apiExtensionData(w http.ResponseWriter, r *http.Request, c *apiCall) {
	id := r.PathValue("ref")
	missing := func() { apiFail(w, r, http.StatusNotFound, "not_found", "aucune extension en marche ne répond ici") }
	if s.Running == nil {
		missing()
		return
	}
	needs, ok := s.Running.Needs(id)
	if !ok {
		missing()
		return
	}
	for _, p := range needs {
		if !c.token.Has(p) {
			apiFail(w, r, http.StatusForbidden, "insufficient_scope", "cette extension lit "+p+" : ce jeton n'a pas ce droit")
			return
		}
	}
	raw, err := s.Running.API(r.Context(), id, protocol.APIParams{Path: strings.Trim(r.PathValue("path"), "/"), Query: firstValues(r.URL.Query())})
	var pe *protocol.Error
	switch {
	case err == nil:
		writeAPI(w, r, http.StatusOK, json.RawMessage(orNull(raw)))
	case errors.Is(err, extension.ErrNotRunning), errors.Is(err, extension.ErrNoAPI), errors.As(err, &pe) && pe.Code == protocol.CodeNotFound:
		missing()
	default:
		s.Logf("api: extension %s: %v", id, err)
		apiFail(w, r, http.StatusBadGateway, "extension_error", "l'extension n'a pas pu répondre")
	}
}

// extensionHook receives a message for an extension, outside the console:
// no session, no cookie. The errors say nothing about what exists.
func (s *Server) extensionHook(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.Running == nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if !s.limiter.allow("hook:"+s.clientIP(r), s.Now()) {
		w.Header().Set("Retry-After", "1")
		http.Error(w, "too many requests", http.StatusTooManyRequests)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, extension.MaxHookBody))
	if err != nil {
		http.Error(w, "message too large, or cut", http.StatusRequestEntityTooLarge)
		return
	}
	if !utf8.Valid(body) {
		http.Error(w, "text expected, in UTF-8", http.StatusUnsupportedMediaType)
		return
	}
	id := r.PathValue("id")
	err = s.Running.Hook(r.Context(), id, r.PathValue("token"), protocol.WebhookParams{Name: r.PathValue("name"),
		Headers: extension.HookHeaders(r.Header), Query: firstValues(r.URL.Query()), Body: string(body)})
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, extension.ErrNoHook):
		http.Error(w, "not found", http.StatusNotFound)
	case errors.Is(err, extension.ErrBusy):
		w.Header().Set("Retry-After", "10")
		http.Error(w, "too many requests", http.StatusTooManyRequests)
	default: // stopped, or it failed: worth another try
		s.Logf("web: webhook of %s: %v", id, err)
		w.Header().Set("Retry-After", "60")
		http.Error(w, "try again later", http.StatusServiceUnavailable)
	}
}

func orNull(raw json.RawMessage) []byte {
	if len(bytes.TrimSpace(raw)) == 0 {
		return []byte("null")
	}
	return raw
}
