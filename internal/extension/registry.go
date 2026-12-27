package extension

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/internal/httpx"
)

// A catalogue is a JSON file that someone publishes at an https address:
// extensions they chose, where each is released and the key that signs it.
// Cairn has none of its own, and reads one only when a person asks. Being
// listed gives nothing: an extension is still checked, then approved.

const (
	maxCatalogue        = 512 << 10
	maxCatalogueEntries = 500
)

// Catalogue is the file.
type Catalogue struct {
	Schema     int     `json:"schema"` // 1
	Name       string  `json:"name"`
	Extensions []Entry `json:"extensions"`
}

// Entry is one extension of a catalogue.
type Entry struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Author      string `json:"author"`
	Repository  string `json:"repository"` // OWNER/REPO on GitHub, whose releases are installed
	TagPrefix   string `json:"tag_prefix"` // of those of this extension, when the repository has several: "transfer/"
	Key         string `json:"key"`        // public key that must have signed them
}

// Fingerprint is the short form of the key.
func (e Entry) Fingerprint() string { return KeyFingerprint(e.Key) }

func plainText(s string, max int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= max && !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) })
}

// ParseCatalogue checks a whole file: one wrong entry refuses it, so that
// its author sees it. Unknown fields are ignored, for later versions.
func ParseCatalogue(raw []byte) (*Catalogue, error) {
	var c Catalogue
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, errors.New("ce n'est pas un catalogue : le fichier n'est pas du JSON attendu")
	}
	switch {
	case c.Schema != 1:
		return nil, fmt.Errorf("catalogue de format %d : cette version de Cairn lit le format 1", c.Schema)
	case strings.TrimSpace(c.Name) == "" || !plainText(c.Name, 80):
		return nil, errors.New("le catalogue doit avoir un nom de 80 caractères au plus")
	case len(c.Extensions) > maxCatalogueEntries:
		return nil, fmt.Errorf("plus de %d extensions dans le catalogue", maxCatalogueEntries)
	}
	seen := map[string]bool{}
	for i, e := range c.Extensions {
		bad := func(what string) (*Catalogue, error) {
			return nil, fmt.Errorf("extension n° %d du catalogue : %s", i+1, what)
		}
		if CheckID(e.ID) != nil {
			return bad("identifiant invalide")
		}
		if seen[e.ID] {
			return bad(e.ID + " est déjà dans la liste")
		}
		seen[e.ID] = true
		if strings.TrimSpace(e.Name) == "" || !plainText(e.Name, 80) || !plainText(e.Description, 300) || !plainText(e.Author, 100) {
			return bad("nom, description ou auteur absent ou trop long")
		}
		if repo, tag, ok := ParseGitHub(e.Repository); !ok || tag != "" || repo != e.Repository {
			return bad("dépôt attendu sous la forme propriétaire/dépôt")
		}
		if !checkPrefix(e.TagPrefix) {
			return bad("préfixe d'étiquette attendu sous la forme nom/")
		}
		if key, err := base64.StdEncoding.DecodeString(e.Key); err != nil || len(key) != ed25519.PublicKeySize || base64.StdEncoding.EncodeToString(key) != e.Key {
			return bad("clé publique absente ou invalide")
		}
	}
	return &c, nil
}

// githubFile reads github:OWNER/REPO/PATH.json, a catalogue kept in a
// repository, on its main branch.
func githubFile(address string) (repo, path string, ok bool) {
	rest, ok := strings.CutPrefix(address, githubPrefix)
	if f := strings.SplitN(rest, "/", 3); ok && len(f) == 3 && len(address) <= 500 {
		repo, path = f[0]+"/"+f[1], f[2]
	}
	return repo, path, repoRE.MatchString(repo) && !strings.Contains(address, "..") && catalogueFileRE.MatchString(path)
}

var catalogueFileRE = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*\.json$`)

// CheckCatalogueURL accepts an https address without password, or a file of a
// GitHub repository.
func CheckCatalogueURL(raw string) bool {
	if _, _, ok := githubFile(raw); ok {
		return true
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Fragment == "" && len(raw) <= 500 && plainText(raw, 500)
}

// catalogueClient only reaches public addresses: the file is written by
// someone else, and so are its redirections.
func catalogueClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy, tr.DialContext = nil, httpx.PublicDialer(10*time.Second).DialContext
	return &http.Client{Transport: tr, Timeout: 20 * time.Second}
}

// ReadCatalogue downloads a catalogue, from g when it is in a repository.
// client nil: the public Internet.
func ReadCatalogue(ctx context.Context, client *http.Client, g *GitHub, address string) (*Catalogue, error) {
	if repo, path, ok := githubFile(address); ok {
		raw, err := g.small(ctx, g.api()+"/repos/"+repo+"/contents/"+path, "application/vnd.github.raw+json", maxCatalogue)
		if err != nil {
			return nil, err
		}
		return ParseCatalogue(raw)
	}
	if !CheckCatalogueURL(address) {
		return nil, errors.New("adresse de catalogue invalide")
	}
	if client == nil {
		client = catalogueClient()
		defer client.CloseIdleConnections()
	}
	c := *client
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 || req.URL.Scheme != "https" {
			return errors.New("redirection refusée")
		}
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, errors.New("adresse de catalogue invalide")
	}
	req.Header.Set("User-Agent", "cairn")
	req.Header.Set("Accept", "application/json")
	res, err := c.Do(req)
	if errors.Is(err, httpx.ErrNotPublic) {
		return nil, errors.New("un catalogue doit être sur une adresse publique d'Internet")
	}
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the address
		}
		return nil, fmt.Errorf("catalogue injoignable : %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("le catalogue a répondu %d", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxCatalogue+1))
	if err != nil {
		return nil, errors.New("lecture du catalogue interrompue")
	}
	if len(raw) > maxCatalogue {
		return nil, errors.New("catalogue trop gros : 512 Ko au plus")
	}
	return ParseCatalogue(raw)
}

// InstallListed installs the latest release of an extension of a
// catalogue, if the key of the catalogue signed it.
func (a *Admin) InstallListed(ctx context.Context, g *GitHub, actor string, e Entry) (*Installed, error) {
	rel, err := g.Release(ctx, e.Repository, e.TagPrefix)
	if err != nil {
		return nil, err
	}
	o, c, err := g.Offer(ctx, rel)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	o.ID, o.Signer = e.ID, e.Key
	return a.Install(ctx, actor, o)
}
