package portal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/internal/transfer"
)

// An owner asks for a server they have elsewhere to be copied here. The
// portal only keeps the request, sealed: it connects to nothing.

const requestsKey = "requests"

var requestLabels = map[string]string{
	tenant.RequestWaiting:   "En attente",
	tenant.RequestAccepted:  "Copie en cours chez nous",
	tenant.RequestDone:      "Terminée",
	tenant.RequestFailed:    "Annulée par notre équipe, votre serveur a été remis comme avant",
	tenant.RequestRefused:   "Refusée",
	tenant.RequestCancelled: "Annulée",
	tenant.RequestExpired:   "Expirée",
}

type requestRow struct {
	tenant.Request
	Label   string
	Waiting bool
}

type requestsData struct {
	List     []requestRow
	Import   bool             // the form
	Services []tenant.Service // those with a server
	Chosen   string
	Note     string
	Folder   string
	HostKey  string
	Lines    []struct{} // for the databases
	Error    msg
}

func (s *Server) requests(w http.ResponseWriter, r *http.Request, v *visit) {
	s.showRequests(w, r, http.StatusOK, v, nil)
}

func (s *Server) showRequests(w http.ResponseWriter, r *http.Request, code int, v *visit, problem error) {
	if !v.set.Requests && !v.set.BackupRequests {
		s.after(w, r, v, "", msg{}, store.ErrNotFound)
		return
	}
	list, err := s.Store.RequestsOfCustomer(r.Context(), v.access.Customer)
	if err != nil {
		s.fail(w, r, v.set, err)
		return
	}
	d := requestsData{Import: v.set.Requests, Chosen: r.FormValue("service"), Note: r.PostFormValue("note"), Folder: r.PostFormValue("folder"), HostKey: r.PostFormValue("host_key"), Lines: make([]struct{}, transfer.MaxDatabases)}
	if problem != nil {
		d.Error = m(problem.Error())
	}
	slices.Reverse(list)
	for _, x := range list {
		st := x.StateAt(s.Now())
		d.List = append(d.List, requestRow{x, requestLabels[st], st == tenant.RequestWaiting})
	}
	for _, sv := range v.list() {
		if sv.Server != nil {
			d.Services = append(d.Services, sv)
		}
	}
	desc := "Faire copier un serveur que vous avez ailleurs sur un de vos serveurs ici."
	if !d.Import {
		desc = "Ce que vous avez demandé à notre équipe, et sa réponse."
	}
	s.render(w, r, code, "requests", v, page{Title: "Mes demandes", Desc: desc, Nav: requestsKey, Data: d})
}

func (s *Server) requestSend(w http.ResponseWriter, r *http.Request, v *visit) {
	err := s.newRequest(r, v)
	switch {
	case err == nil:
		s.redirect(w, r, v, "/demandes", &flash{Tone: "ok", Text: m("Demande envoyée. Notre équipe vous répond ici.")})
	case errors.Is(err, store.ErrNotFound) || !known(err):
		s.after(w, r, v, "", msg{}, err)
	default:
		s.showRequests(w, r, http.StatusUnprocessableEntity, v, err)
	}
}

func (s *Server) newRequest(r *http.Request, v *visit) error {
	if !v.set.Requests {
		return store.ErrNotFound
	}
	o := transfer.Outside{Address: strings.TrimSpace(r.PostFormValue("address")), Key: strings.TrimSpace(r.PostFormValue("key"))}
	from, err := elsewhere(r, &o)
	if err != nil {
		return err
	}
	if o.Databases, err = transfer.ParseDatabases(r.PostForm["db_address"], r.PostForm["db_password"]); errors.Is(err, transfer.ErrDatabaseTwice) {
		return errors.New("Deux bases à copier ont le même nom : faites deux demandes")
	} else if err != nil {
		return errors.New("Donnez l'adresse d'une base sous la forme mysql://compte@serveur:3306/base, et son mot de passe dans l'autre champ")
	}
	if a := strings.TrimSpace(r.PostFormValue("pg_address")); a != "" {
		d, err := transfer.ParsePostgres(a, r.PostFormValue("pg_password"))
		if err != nil {
			return errors.New("Donnez l'adresse d'une base PostgreSQL sous la forme postgres://compte@serveur:5432/base, et son mot de passe dans l'autre champ")
		}
		d.Public = true
		o.Postgres = &transfer.PostgresCopy{From: d}
	}
	var sv tenant.Service
	if v.view != nil {
		sv, _ = v.view.Service(r.PostFormValue("service"))
	}
	if sv.Server == nil {
		return errors.New("Choisissez un de vos services")
	}
	if r.PostFormValue("agree") == "" {
		return errors.New("Cochez la case pour donner votre accord")
	}
	note, err := tenant.CleanNote(r.PostFormValue("note"))
	if err != nil {
		return err
	}
	refs, _ := v.view.ServiceRefs([]string{sv.ID})
	q := tenant.Request{ID: tenant.NewID(), Customer: v.access.Customer, Service: refs[0], Name: sv.Name, Account: v.acc.ID, From: from, Note: note}
	access, err := json.Marshal(o)
	if err != nil {
		return err
	}
	if q.Access, err = s.Box.SealReady(string(access), q.AccessContext()); err != nil {
		s.Logf("portal: request: %v", err)
		return errors.New("Les demandes ne sont pas disponibles pour le moment : contactez-nous")
	}
	err = s.audited(r, v.acc.ID, "client.request", v.access.Customer, "demande "+q.ID, func(ctx context.Context) error {
		return tenant.SendRequest(ctx, s.Store, q, s.Now())
	})
	s.did(r, v, err, tenant.EventRequest, q.Name)
	return err
}

// elsewhere completes and checks where the server is, and names it without a
// secret. Nothing is reached from here: the staff sees what answers.
func elsewhere(r *http.Request, o *transfer.Outside) (string, error) {
	if len(o.Address) > 4000 || len(o.Key) > 500 {
		return "", errWhere
	}
	if !transfer.IsSFTP(o.Address) {
		u, err := url.Parse(o.Address)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			return "", errWhere
		}
		return u.Host, nil
	}
	host := transfer.SFTPHost(o.Address)
	if host == "" {
		return "", errors.New("Donnez l'adresse SFTP sous la forme sftp://compte@serveur:port, sans mot de passe")
	}
	o.SSHKey, o.Folder, o.HostKey = strings.TrimSpace(r.PostFormValue("ssh_key")), strings.TrimSpace(r.PostFormValue("folder")), strings.TrimSpace(r.PostFormValue("host_key"))
	switch {
	case o.Key == "" && o.SSHKey == "":
		return "", errors.New("Donnez le mot de passe du compte SFTP, ou sa clé SSH")
	case len(o.Folder) > 500:
		return "", errors.New("Dossier : 500 caractères au plus")
	case o.HostKey != "" && !hostKeyForm.MatchString(o.HostKey):
		return "", errors.New("L'empreinte du serveur SFTP commence par SHA256: suivi de 43 caractères. Laissez vide si vous ne l'avez pas")
	case len(o.SSHKey) > transfer.MaxSSHKey:
		return "", errSSHKey
	}
	if o.SSHKey != "" {
		switch err := transfer.CheckSSHKey(o.SSHKey, o.Key); {
		case errors.Is(err, transfer.ErrKeyPuTTY):
			return "", errors.New("Cette clé SSH est au format PuTTY : exportez-la au format OpenSSH, dans le menu Conversions de PuTTYgen")
		case errors.Is(err, transfer.ErrKeyLocked):
			return "", errors.New("Cette clé SSH est protégée : écrivez sa phrase secrète dans le champ du mot de passe")
		case err != nil:
			return "", errSSHKey
		}
	}
	return transfer.SFTPLabel + host, nil
}

var (
	errWhere    = errors.New("Donnez une adresse complète, qui commence par https:// ou sftp://")
	errSSHKey   = errors.New("Cette clé SSH n'est pas lisible : donnez la clé privée entière, au format OpenSSH ou PEM")
	hostKeyForm = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)
)

// backupAsk asks for a backup kept elsewhere to be put back: the staff
// starts it, or refuses.
func (s *Server) backupAsk(w http.ResponseWriter, r *http.Request, v *visit) {
	d := aBackup(v, r)
	if d == nil || !d.Ask {
		s.noBackup(w, r, v)
		return
	}
	at := "/sauvegardes/" + d.Service.ID + "/" + d.Backup.Stored
	note, err := tenant.CleanNote(r.PostFormValue("note"))
	if err == nil && r.PostFormValue("confirmation") == "" {
		err = errors.New("Cochez la case pour donner votre accord")
	}
	if err == nil {
		err = s.sameBackup(r.Context(), v, d.Backup.Stored)
	}
	if err == nil {
		refs, _ := v.view.ServiceRefs([]string{d.Service.ID})
		q := tenant.Request{ID: tenant.NewID(), Customer: v.access.Customer, Service: refs[0], Name: d.Service.Name, Account: v.acc.ID, From: d.Backup.Name, Backup: d.Backup.Stored, Note: note}
		err = s.audited(r, v.acc.ID, "client.request", v.access.Customer, "sauvegarde, demande "+q.ID, func(ctx context.Context) error {
			return tenant.SendRequest(ctx, s.Store, q, s.Now())
		})
		s.did(r, v, err, tenant.EventRequest, q.Name)
	}
	switch {
	case err == nil:
		s.redirect(w, r, v, "/demandes", &flash{Tone: "ok", Text: m("Demande envoyée. Notre équipe vous répond ici.")})
	case !known(err):
		s.fail(w, r, v.set, err)
	default:
		s.redirect(w, r, v, at, &flash{Tone: "bad", Text: m(err.Error())})
	}
}

// sameBackup refuses a second request for a backup already asked.
func (s *Server) sameBackup(ctx context.Context, v *visit, id string) error {
	list, err := s.Store.RequestsOfCustomer(ctx, v.access.Customer)
	if err == nil && slices.ContainsFunc(list, func(x tenant.Request) bool { return x.Backup == id && x.Waiting(s.Now()) }) {
		err = errAsked
	}
	return err
}

var errAsked = errors.New("Vous avez déjà demandé cette sauvegarde : la réponse arrivera dans Mes demandes")

func (s *Server) requestCancel(w http.ResponseWriter, r *http.Request, v *visit) {
	// Theirs, or it does not exist.
	q, err := s.Store.ClientRequest(r.Context(), r.PathValue("id"))
	if err == nil && (q.Customer != v.access.Customer || !q.Waiting(s.Now())) {
		err = store.ErrNotFound
	}
	if err == nil {
		err = s.audited(r, v.acc.ID, "client.unrequest", v.access.Customer, "demande "+q.ID, func(ctx context.Context) error {
			ok, err := s.Store.CloseClientRequest(ctx, q.Close(tenant.RequestCancelled, "client:"+v.acc.ID, "", s.Now()), tenant.RequestWaiting)
			if err == nil && !ok {
				err = store.ErrNotFound
			}
			return err
		})
		s.did(r, v, err, tenant.EventRequestEnd, q.Name)
	}
	s.after(w, r, v, "/demandes", m("Demande annulée."), err)
}
