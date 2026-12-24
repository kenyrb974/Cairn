package extension

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/store"
)

// Extensions may be installed from the releases of a public GitHub
// repository. Cairn asks GitHub only when an administrator does.

const githubPrefix = "github:"

// ParseGitHub reads github:OWNER/REPO, OWNER/REPO or the address of a
// repository or of one of its releases, with an optional @TAG.
func ParseGitHub(s string) (repo, tag string, ok bool) {
	s = strings.TrimSuffix(strings.TrimSpace(s), "/")
	s = strings.TrimPrefix(s, githubPrefix)
	if rest, isURL := strings.CutPrefix(s, "https://github.com/"); isURL {
		rest = strings.TrimSuffix(rest, "/releases/latest")
		rest = strings.TrimSuffix(rest, "/releases")
		if before, after, found := strings.Cut(rest, "/releases/tag/"); found {
			after, err := url.PathUnescape(after)
			if err != nil {
				return "", "", false
			}
			rest = before + "@" + after
		}
		s = rest
	}
	repo, tag, _ = strings.Cut(s, "@")
	repo = strings.TrimSuffix(repo, ".git")
	if !repoRE.MatchString(repo) || strings.Contains(repo, "..") || !tagRE.MatchString(tag) {
		return "", "", false
	}
	return repo, tag, true
}

var tagRE = regexp.MustCompile(`^[A-Za-z0-9._+/-]{0,100}$`)

// GitHub reads releases. The zero value talks to api.github.com.
type GitHub struct {
	API    string       // tests replace it
	Client *http.Client // and this
}

// Release is a published version, and its archive for this machine.
type Release struct {
	Repo    string
	Tag     string
	Page    string
	Version string // of the tag, without v; "" when it is not a version

	archive, signature, sums asset
}

type asset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"` // "sha256:..."
}

func (g *GitHub) client() *http.Client {
	if g.Client != nil {
		return g.Client
	}
	return &http.Client{Timeout: 3 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		h := req.URL.Hostname()
		if len(via) > 5 || req.URL.Scheme != "https" || h != "github.com" && h != "api.github.com" && !strings.HasSuffix(h, ".githubusercontent.com") {
			return errors.New("redirection hors de GitHub refusée")
		}
		return nil
	}}
}

func (g *GitHub) get(ctx context.Context, address, accept string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "cairn")
	req.Header.Set("Accept", accept)
	res, err := g.client().Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("GitHub injoignable : %w", err)
	}
	switch res.StatusCode {
	case http.StatusOK:
		return res.Body, nil
	case http.StatusNotFound:
		err = errors.New("GitHub ne connaît pas ce dépôt public ou cette version publiée")
	case http.StatusForbidden, http.StatusTooManyRequests:
		err = errors.New("GitHub limite le nombre de demandes : réessaie dans une heure")
	default:
		err = fmt.Errorf("GitHub a répondu %s", res.Status)
	}
	res.Body.Close()
	return nil, err
}

func (g *GitHub) small(ctx context.Context, address, accept string, max int64) ([]byte, error) {
	body, err := g.get(ctx, address, accept)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	b, err := io.ReadAll(io.LimitReader(body, max+1))
	if err == nil && int64(len(b)) > max {
		err = errors.New("réponse de GitHub trop longue")
	}
	return b, err
}

// Release finds a version, the latest one when tag is empty.
func (g *GitHub) Release(ctx context.Context, repo, tag string) (*Release, error) {
	if r, t, ok := ParseGitHub(repo + "@" + tag); !ok || r != repo || t != tag {
		return nil, fmt.Errorf("dépôt %q invalide : attendu propriétaire/dépôt", repo)
	}
	api := g.API
	if api == "" {
		api = "https://api.github.com"
	}
	address := api + "/repos/" + repo + "/releases/latest"
	if tag != "" {
		address = api + "/repos/" + repo + "/releases/tags/" + url.PathEscape(tag)
	}
	raw, err := g.small(ctx, address, "application/vnd.github+json", 4<<20)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Tag    string  `json:"tag_name"`
		Page   string  `json:"html_url"`
		Assets []asset `json:"assets"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("réponse de GitHub illisible : %w", err)
	}
	rel := &Release{Repo: repo, Tag: doc.Tag, Page: doc.Page}
	if v, err := ParseSemver(strings.TrimPrefix(doc.Tag, "v")); err == nil {
		rel.Version = v.String()
	}
	if rel.archive, err = pickArchive(doc.Assets, runtime.GOOS, runtime.GOARCH); err != nil {
		return nil, fmt.Errorf("%s %s : %w", repo, doc.Tag, err)
	}
	for _, a := range doc.Assets {
		switch a.Name {
		case rel.archive.Name + ".sig":
			rel.signature = a
		case "SHA256SUMS":
			rel.sums = a
		}
	}
	return rel, nil
}

var platformRE = regexp.MustCompile(`(linux|windows|darwin|freebsd)[-_](amd64|arm64)`)

// pickArchive: the .tar.gz named after this platform (…-linux-amd64.tar.gz),
// or the only one that names none.
func pickArchive(list []asset, goos, arch string) (asset, error) {
	var any []asset
	for _, a := range list {
		if !strings.HasSuffix(a.Name, ".tar.gz") {
			continue
		}
		switch p := platformRE.FindStringSubmatch(a.Name); {
		case p == nil:
			any = append(any, a)
		case p[1] == goos && p[2] == arch:
			return a, nil
		}
	}
	switch len(any) {
	case 0:
		return asset{}, fmt.Errorf("aucune archive .tar.gz pour %s/%s", goos, arch)
	case 1:
		return any[0], nil
	}
	return asset{}, errors.New("plusieurs archives .tar.gz : impossible de choisir")
}

// Offer downloads a release. Close it once installed.
func (g *GitHub) Offer(ctx context.Context, r *Release) (Offer, io.Closer, error) {
	o := Offer{Source: githubPrefix + r.Repo + "@" + r.Tag}
	if sum, ok := strings.CutPrefix(r.archive.Digest, "sha256:"); ok {
		o.SHA256 = sum
	} else if r.sums.URL != "" {
		raw, err := g.small(ctx, r.sums.URL, "*/*", 64<<10)
		if err != nil {
			return o, nil, err
		}
		for line := range strings.Lines(string(raw)) {
			if f := strings.Fields(line); len(f) == 2 && strings.TrimPrefix(f[1], "*") == r.archive.Name {
				o.SHA256 = f[0]
			}
		}
		if o.SHA256 == "" {
			return o, nil, fmt.Errorf("SHA256SUMS ne parle pas de %s", r.archive.Name)
		}
	}
	if r.signature.URL != "" {
		var err error
		if o.Signature, err = g.small(ctx, r.signature.URL, "*/*", 4096); err != nil {
			return o, nil, err
		}
	}
	body, err := g.get(ctx, r.archive.URL, "*/*")
	if err != nil {
		return o, nil, err
	}
	o.Archive = body
	return o, body, nil
}

// InstallGitHub installs or updates from a release. id, when set, is the
// extension expected in it.
func (a *Admin) InstallGitHub(ctx context.Context, g *GitHub, actor, repo, tag, id string, allowUnsigned bool) (*Installed, error) {
	rel, err := g.Release(ctx, repo, tag)
	if err != nil {
		return nil, err
	}
	o, c, err := g.Offer(ctx, rel)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	o.ID, o.AllowUnsigned = id, allowUnsigned
	return a.Install(ctx, actor, o)
}

// RepoOf is where the updates of an extension are published, "" when
// nobody said: the repository it was installed from, or its manifest's.
func RepoOf(e store.Extension) string {
	i := slices.IndexFunc(e.Packages, func(p store.ExtensionPackage) bool { return p.Version == e.Version })
	if i < 0 {
		return ""
	}
	if strings.HasPrefix(e.Packages[i].Source, githubPrefix) {
		if repo, _, ok := ParseGitHub(e.Packages[i].Source); ok {
			return repo
		}
	}
	if m, err := ManifestOf(e, e.Version); err == nil {
		return m.Repository
	}
	return ""
}

// ErrNoRepo: no repository to ask for updates.
var ErrNoRepo = errors.New("elle n'indique aucun dépôt GitHub : installe la nouvelle version à partir de son archive")

// Newer returns the latest release when it is newer than what is
// installed, waiting versions included. Nil: up to date.
func (g *GitHub) Newer(ctx context.Context, e store.Extension) (*Release, error) {
	repo := RepoOf(e)
	if repo == "" {
		return nil, ErrNoRepo
	}
	rel, err := g.Release(ctx, repo, "")
	if err != nil {
		return nil, err
	}
	there, err := ParseSemver(rel.Version)
	if err != nil {
		return nil, fmt.Errorf("le nom de la dernière version publiée (%s) n'est pas un numéro de version", cut(rel.Tag, 40))
	}
	for _, v := range []string{e.Version, e.Pending} {
		if here, err := ParseSemver(v); err == nil && there.Compare(here) <= 0 {
			return nil, nil
		}
	}
	return rel, nil
}
