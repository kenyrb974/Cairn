package portal

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
	"github.com/kenyrb974/cairn/internal/tenant"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

// What the client API does, and the pages of extensions. The same functions
// as the pages of the portal, so the same checks. A call never waits: it
// answers 202 with an action to follow.

type apiAction struct {
	ID        string            `json:"id"`
	Kind      string            `json:"kind"`  // restart, backup, restore, download, protect, unprotect, export, or form
	State     string            `json:"state"` // waiting, running, done, failed
	Service   string            `json:"service,omitempty"`
	Backup    string            `json:"backup,omitempty"`
	URL       string            `json:"url,omitempty"` // of a download
	URLUntil  *time.Time        `json:"url_until,omitempty"`
	Page      string            `json:"page,omitempty"`
	Path      string            `json:"path,omitempty"` // of the page
	Form      string            `json:"form,omitempty"`
	Message   string            `json:"message,omitempty"`
	Fields    map[string]string `json:"fields,omitempty"` // problems, by field
	CreatedAt time.Time         `json:"created_at"`
	EndedAt   *time.Time        `json:"ended_at"`
}

type apiPage struct {
	ID         string         `json:"id"`
	Label      string         `json:"label"`
	PreparedAt time.Time      `json:"prepared_at"`
	View       *protocol.View `json:"view,omitempty"`
	// Versions, by form: to send back, so that what is agreed to is what
	// was read.
	Versions map[string]string `json:"versions,omitempty"`
	Path     string            `json:"path,omitempty"`  // of this page
	Pages    []apiSubPage      `json:"pages,omitempty"` // the others: ?path=
}

type apiSubPage struct {
	Path  string `json:"path"`
	Label string `json:"label"`
}

func (s *Server) apiPageOf(r *http.Request, p tenant.Page) apiPage {
	out := apiPage{ID: p.Extension, Label: p.LabelIn(s.langOf(r)), PreparedAt: p.At}
	for _, m := range p.More {
		out.Pages = append(out.Pages, apiSubPage{m.Path, m.LabelIn(s.langOf(r))})
	}
	return out
}

func (s *Server) apiActions(mux *http.ServeMux) {
	mux.Handle("POST /api/v1/services/{id}/restart", s.token(tenant.SecRestart, s.apiRestart))
	mux.Handle("POST /api/v1/services/{id}/backups", s.token(tenant.SecBackupMake, func(w http.ResponseWriter, r *http.Request, c *apiCall) { s.apiBackupAct(w, r, c, tenant.ActionBackup) }))
	mux.Handle("POST /api/v1/services/{id}/backups/{backup}/restore", s.token(tenant.SecBackupRestore, func(w http.ResponseWriter, r *http.Request, c *apiCall) {
		s.apiBackupAct(w, r, c, tenant.ActionRestore)
	}))
	mux.Handle("POST /api/v1/services/{id}/backups/{backup}/download", s.token(tenant.SecBackupDownload, func(w http.ResponseWriter, r *http.Request, c *apiCall) {
		s.apiBackupAct(w, r, c, tenant.ActionDownload)
	}))
	mux.Handle("POST /api/v1/services/{id}/backups/{backup}/protect", s.token(tenant.SecBackupMake, func(w http.ResponseWriter, r *http.Request, c *apiCall) {
		s.apiBackupAct(w, r, c, tenant.ActionLock)
	}))
	mux.Handle("POST /api/v1/services/{id}/backups/{backup}/unprotect", s.token(tenant.SecBackupMake, func(w http.ResponseWriter, r *http.Request, c *apiCall) {
		s.apiBackupAct(w, r, c, tenant.ActionUnlock)
	}))
	mux.Handle("GET /api/v1/actions/{id}", s.token("", s.apiActionGet))
	mux.Handle("GET /api/v1/pages", s.token(tenant.SecPages, func(w http.ResponseWriter, r *http.Request, c *apiCall) {
		out := []apiPage{}
		for _, p := range s.extensionPages(r.Context(), c.visit()) {
			out = append(out, s.apiPageOf(r, p))
		}
		reply(w, c, out)
	}))
	mux.Handle("GET /api/v1/pages/{extension}", s.token(tenant.SecPages, func(w http.ResponseWriter, r *http.Request, c *apiCall) {
		d := s.extensionData(r, c.visit(), r.PathValue("extension"), r.URL.Query().Get("path"))
		if d == nil {
			refuse(w, http.StatusNotFound, "not_found", "unknown page")
			return
		}
		for _, b := range d.View.Blocks { // the page does not show them either
			if b.Form != nil {
				b.Form.Fields = slices.DeleteFunc(b.Form.Fields, func(f protocol.Field) bool { return f.Type == protocol.FieldHidden })
			}
		}
		out := s.apiPageOf(r, d.Page)
		out.View, out.Versions, out.Path = &d.View, d.Versions, d.Path
		reply(w, c, out)
	}))
	mux.Handle("POST /api/v1/pages/{extension}/forms/{form}", s.token(tenant.SecPages, s.apiForm))
}

// visit is this call as a page of the portal sees one: the pages of extensions
// are those of the access itself, once the token was given SecPages.
func (c *apiCall) visit() *visit { return &visit{access: c.full, view: c.view, set: c.set} }

func (c *apiCall) by() string { return ", jeton d'API " + c.token }

func (s *Server) apiRestart(w http.ResponseWriter, r *http.Request, c *apiCall) {
	sv, ok := c.view.Service(r.PathValue("id"))
	if !ok {
		refuse(w, http.StatusNotFound, "not_found", "unknown service")
		return
	}
	s.apiSend(w, r, c, tenant.ActionRestart, sv, "")
}

func (s *Server) apiBackupAct(w http.ResponseWriter, r *http.Request, c *apiCall, action string) {
	sv, ok := c.view.Service(r.PathValue("id"))
	if !ok {
		refuse(w, http.StatusNotFound, "not_found", "unknown service")
		return
	}
	id := r.PathValue("backup")
	if action != tenant.ActionBackup {
		if _, ok := sv.Backup(id); !ok {
			refuse(w, http.StatusNotFound, "not_found", "unknown backup, or not one the panel can give back")
			return
		}
	}
	if action == tenant.ActionRestore {
		var in struct {
			Confirm bool `json:"confirm"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&in); err != nil || !in.Confirm {
			refuse(w, http.StatusUnprocessableEntity, "not_confirmed", `the files of the server will be replaced: send {"confirm": true}`)
			return
		}
	}
	s.apiSend(w, r, c, action, sv, id)
}

func (s *Server) apiSend(w http.ResponseWriter, r *http.Request, c *apiCall, action string, sv tenant.Service, backup string) {
	e, code, err := s.sendAction(r, c.set, c.full, action, sv, backup, c.by())
	switch {
	case code == http.StatusConflict:
		refuse(w, code, "not_available", "not possible on this server: not allowed here, suspended, or no server")
	case errors.Is(err, tenant.Actions[action].Again):
		refuse(w, code, "too_soon", "done a moment ago on this server, or still going on")
	case code == http.StatusTooManyRequests:
		refuse(w, code, "rate_limited", "too many times in an hour")
	case code != 0:
		refuse(w, code, "unavailable", "try again later")
	default:
		s.accepted(w, r, c, e)
	}
}

func (s *Server) accepted(w http.ResponseWriter, r *http.Request, c *apiCall, e tenant.Entry) {
	w.Header().Set("Location", "/api/v1/actions/"+e.ID)
	answer(w, http.StatusAccepted, c, s.toAction(r, c, e))
}

func (s *Server) apiActionGet(w http.ResponseWriter, r *http.Request, c *apiCall) {
	e, err := s.Store.EntryByID(r.Context(), r.PathValue("id"))
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.Logf("portal api: action: %v", err)
		refuse(w, http.StatusServiceUnavailable, "unavailable", "try again later")
		return
	}
	if err != nil || !c.follows(e) {
		refuse(w, http.StatusNotFound, "not_found", "unknown action, or older than a day")
		return
	}
	reply(w, c, s.toAction(r, c, e))
}

// follows: of this customer, and of the kind and the service this token opens.
func (c *apiCall) follows(e tenant.Entry) bool {
	if e.Customer != c.access.Customer {
		return false
	}
	if e.Extension != "" {
		return c.full.Sees(e.Extension) && (c.full.Owner || e.Account == c.full.Account) && c.access.Can(tenant.SecPages)
	}
	_, ok := c.view.Service(e.Service)
	return ok && c.access.Can(tenant.Actions[e.Form].Section) && (c.full.Owner || !tenant.Actions[e.Form].Owner)
}

var apiKinds = map[string]string{tenant.ActionRestart: "restart", tenant.ActionBackup: "backup", tenant.ActionRestore: "restore", tenant.ActionDownload: "download",
	tenant.ActionLock: "protect", tenant.ActionUnlock: "unprotect", tenant.ActionExport: "export"}

func (s *Server) toAction(r *http.Request, c *apiCall, e tenant.Entry) apiAction {
	out := apiAction{ID: e.ID, Kind: apiKinds[e.Form], State: e.State, Service: e.Service, Backup: e.Backup, CreatedAt: e.CreatedAt, EndedAt: e.EndedAt}
	if e.Extension != "" {
		out.Kind, out.Page, out.Path, out.Form = "form", e.Extension, e.Path, e.Form
	}
	if !e.Over(s.Now()) {
		return out
	}
	if e.State != tenant.EntryDone {
		out.State = tenant.EntryFailed // or nobody ended it
	}
	if e.Extension == "" {
		out.Message = s.say(s.langOf(r), actionResult(e).Text)
		if out.URL = s.linkOf(e, c.full.Account); out.URL != "" {
			out.URLUntil = e.LinkUntil
		}
		return out
	}
	d := extensionData{Errors: map[string]msg{}}
	s.showEntry(&d, e)
	if out.Message, out.Fields = s.say(s.langOf(r), d.Result.Text), e.Errors; d.Result.Tone == "bad" {
		out.State = tenant.EntryFailed
	}
	return out
}

type apiFormIn struct {
	Version string         `json:"version"`
	Values  map[string]any `json:"values"` // texts, numbers, booleans
	Confirm bool           `json:"confirm"`
}

func (s *Server) apiForm(w http.ResponseWriter, r *http.Request, c *apiCall) {
	v := c.visit()
	d := s.extensionData(r, v, r.PathValue("extension"), r.URL.Query().Get("path"))
	form := r.PathValue("form")
	if d == nil || d.Versions[form] == "" {
		refuse(w, http.StatusNotFound, "not_found", "unknown page or form")
		return
	}
	var in apiFormIn
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxFormBytes))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err := dec.Decode(&in); err != nil {
		refuse(w, http.StatusBadRequest, "bad_request", `send JSON: {"version": "...", "values": {...}, "confirm": false}`)
		return
	}
	known := map[string]string{} // type of each field
	for _, b := range d.View.Blocks {
		if b.Form != nil && b.Form.Name == form {
			for _, f := range b.Form.Fields {
				known[f.Name] = string(f.Type)
			}
		}
	}
	values := map[string]string{}
	for _, name := range slices.Sorted(maps.Keys(in.Values)) {
		text, ok := textOf(known[name], in.Values[name])
		if !ok {
			refuse(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("field %.40q: unknown, or not of its type", name))
			return
		}
		values[name] = text
	}
	e, code := s.sendForm(r, v, d, sentForm{name: form, version: in.Version, agreed: in.Confirm, value: func(name string) string { return values[name] }, by: c.by()})
	switch code {
	case 0:
		s.accepted(w, r, c, e)
	case http.StatusConflict:
		refuse(w, code, "version_changed", "read the page again: the version sent is not the one of this form")
	case http.StatusUnprocessableEntity:
		fields, lang := map[string]string{}, s.langOf(r)
		for key, text := range d.Errors {
			name := strings.TrimPrefix(key, form+".")
			if name == "" {
				name = "confirm"
			}
			fields[name] = s.say(lang, text)
		}
		write(w, code, map[string]any{"error": map[string]any{"code": "invalid_fields", "message": "some fields are wrong", "fields": fields}})
	case http.StatusTooManyRequests:
		refuse(w, code, "rate_limited", "too many forms in a row, slow down")
	default:
		refuse(w, code, "unavailable", "try again later")
	}
}

// textOf gives a value as a page would send it.
func textOf(field string, v any) (string, bool) {
	if field == "" || field == protocol.FieldHidden {
		return "", false
	}
	if b, ok := v.(bool); ok != (field == protocol.FieldCheckbox) {
		return "", false
	} else if ok {
		if b {
			return "true", true
		}
		return "", true
	}
	switch v := v.(type) {
	case string:
		return v, true
	case json.Number:
		return v.String(), true
	}
	return "", false
}
