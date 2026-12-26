package web

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/extension"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
)

// The catalogues of extensions: lists published by others, which Cairn
// reads only when a person asks. Nothing starts from here: an extension of
// a catalogue is checked, then approved like any other.

const cataloguePath = extensionsPath + "/catalogue"

func (s *Server) catalogueRoutes(mux *http.ServeMux) {
	if s.Settings == nil || s.Extensions == nil {
		return
	}
	const p = store.PermExtensions
	mux.HandleFunc("GET "+cataloguePath, s.space(p, s.catalogue))
	mux.HandleFunc("POST "+cataloguePath+"/lire", s.writer(p, s.catalogueRead))
	mux.HandleFunc("POST "+cataloguePath+"/adresses", s.writer(p, s.catalogueSave))
	mux.HandleFunc("POST "+cataloguePath+"/github", s.writer(p, s.githubSave))
	mux.HandleFunc("POST "+cataloguePath+"/github/effacer", s.writer(p, s.githubForget))
	mux.HandleFunc("POST "+cataloguePath+"/installer", s.writer(p, s.catalogueInstall))
}

// catalogueCache keeps the last answers, until Cairn stops.
type catalogueCache struct {
	mu sync.Mutex
	m  map[string]catalogueRead
}

type catalogueRead struct {
	list *extension.Catalogue
	err  string
	at   time.Time
}

func (c *catalogueCache) get(address string) catalogueRead {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.m[address]
}

func (c *catalogueCache) set(address string, x catalogueRead) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]catalogueRead{}
	}
	c.m[address] = x
}

// catalogueList: once the console saved a list, even an empty one, it wins.
func (s *Server) catalogueList() []string {
	if st := s.Settings.State(); st.CataloguesMeta.Key != "" {
		return st.Catalogues
	}
	return s.Distribution.Catalogues()
}

type catalogueEntry struct {
	extension.Entry
	Installed string // version
	OtherKey  bool   // the one installed is signed by someone else
}

type catalogueBlock struct {
	Address string
	Name    string
	Error   string
	At      time.Time
	Entries []catalogueEntry
}

type catalogueData struct {
	Blocks  []catalogueBlock
	Text    string // addresses, as typed
	Version int
	Error   string

	Token        bool // a GitHub token is stored
	TokenVersion int
}

func (s *Server) catalogue(w http.ResponseWriter, r *http.Request) {
	s.showCatalogue(w, r, http.StatusOK, strings.Join(s.catalogueList(), "\n"), "")
}

func (s *Server) showCatalogue(w http.ResponseWriter, r *http.Request, status int, text, problem string) {
	installed, err := s.Extensions.Store.Extensions(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	have := map[string]store.Extension{}
	for _, e := range installed {
		have[e.ID] = e
	}
	st := s.Settings.State()
	d := catalogueData{Text: text, Version: st.CataloguesMeta.Version, Error: problem,
		Token: st.GitHubMeta.Key != "", TokenVersion: st.GitHubMeta.Version}
	for _, a := range s.catalogueList() {
		x := s.catalogues.get(a)
		b := catalogueBlock{Address: a, Error: x.err, At: x.at}
		if x.list != nil {
			b.Name = x.list.Name
			for _, e := range x.list.Extensions {
				row := catalogueEntry{Entry: e}
				if h, ok := have[e.ID]; ok {
					row.Installed = h.Version
					p, _ := extension.Package(h, h.Version)
					row.OtherKey = p.SignedBy != e.Key
				}
				b.Entries = append(b.Entries, row)
			}
		}
		d.Blocks = append(d.Blocks, b)
	}
	_, snap, _ := s.loadInventory(r.Context())
	s.render(w, r, status, "extension_catalogue", view{Title: "Catalogue d'extensions", Nav: "extensions", Snapshot: snap,
		Crumbs: []crumb{{"Extensions", extensionsPath}}, Data: d})
}

func (s *Server) catalogueRead(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	var wg sync.WaitGroup
	gh := s.github()
	for _, a := range s.catalogueList() {
		wg.Go(func() {
			x := catalogueRead{at: s.Now()}
			var err error
			if x.list, err = extension.ReadCatalogue(ctx, s.CatalogueClient, gh, a); err != nil {
				x.err = err.Error()
			}
			s.catalogues.set(a, x)
		})
	}
	wg.Wait()
	http.Redirect(w, r, cataloguePath, http.StatusSeeOther)
}

func (s *Server) catalogueSave(w http.ResponseWriter, r *http.Request) {
	text, version, actor := r.PostFormValue("addresses"), formVersion(r), viewerOf(r).Name()
	ctx, cancel := s.detached(r)
	defer cancel()
	list := strings.Split(text, "\n")
	err := s.audited(ctx, actor, "settings.catalogues", "setting:"+settings.KeyCatalogues, truncate(strings.Join(strings.Fields(text), " "), 400), func() error {
		return s.Settings.SaveCatalogues(ctx, list, version, actor)
	})
	if err != nil {
		s.showCatalogue(w, r, http.StatusUnprocessableEntity, text, s.settingError(err))
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Catalogues enregistrés. Cairn les lit quand tu le demandes."})
	http.Redirect(w, r, cataloguePath, http.StatusSeeOther)
}

func (s *Server) githubSave(w http.ResponseWriter, r *http.Request) {
	actor := viewerOf(r).Name()
	ctx, cancel := s.detached(r)
	defer cancel()
	err := s.audited(ctx, actor, "settings.github", "setting:"+settings.KeyGitHub, "jeton", func() error {
		return s.Settings.SaveGitHub(ctx, r.PostFormValue("token"), formVersion(r), actor)
	})
	if err != nil {
		s.showCatalogue(w, r, http.StatusUnprocessableEntity, strings.Join(s.catalogueList(), "\n"), s.settingError(err))
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Jeton GitHub enregistré."})
	http.Redirect(w, r, cataloguePath, http.StatusSeeOther)
}

func (s *Server) githubForget(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := s.detached(r)
	defer cancel()
	err := s.audited(ctx, viewerOf(r).Name(), "settings.github", "setting:"+settings.KeyGitHub, "jeton effacé", func() error {
		return s.Settings.Remove(ctx, settings.KeyGitHub)
	})
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		s.showCatalogue(w, r, http.StatusUnprocessableEntity, strings.Join(s.catalogueList(), "\n"), s.settingError(err))
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Jeton GitHub effacé."})
	http.Redirect(w, r, cataloguePath, http.StatusSeeOther)
}

// catalogueInstall installs what the page showed: the entry comes from the
// last reading, and the key from the form must still be its key.
func (s *Server) catalogueInstall(w http.ResponseWriter, r *http.Request) {
	address, id := r.PostFormValue("catalogue"), r.PostFormValue("id")
	refuse := func(problem string) {
		s.showCatalogue(w, r, http.StatusUnprocessableEntity, strings.Join(s.catalogueList(), "\n"), problem)
	}
	var entry *extension.Entry
	for _, a := range s.catalogueList() {
		if x := s.catalogues.get(a); a == address && x.list != nil {
			for i := range x.list.Extensions {
				if e := &x.list.Extensions[i]; e.ID == id && e.Key == r.PostFormValue("key") {
					entry = e
				}
			}
		}
	}
	if entry == nil {
		refuse("Le catalogue a changé entre-temps : relis-le, puis recommence.")
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	in, err := s.Extensions.InstallListed(ctx, s.github(), viewerOf(r).Name(), *entry)
	if err != nil {
		refuse(extensionError(err))
		return
	}
	s.installed(w, r, in)
}
