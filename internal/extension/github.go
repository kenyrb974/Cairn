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

// Extensions may be installed from the releases of a GitHub repository, a
// private one with a token. Cairn asks GitHub only when an administrator does.

const githubPrefix = "github:"

// ParseGitHub reads github:OWNER/REPO, OWNER/REPO or the address of a
// repository or of one of its releases, with an optional @TAG. A tag that ends
// with a slash, which Git refuses, stands for the last version it begins.
func ParseGitHub(s string) (repo, tag string, ok bool) {
	if s = strings.TrimSpace(s); !strings.Contains(s, "@") {
		s = strings.TrimSuffix(s, "/")
	}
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

// A repository that publishes several extensions begins the tags of each with
// its own prefix: transfer/v1.0.0.
var prefixRE = regexp.MustCompile(`^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*/$`)

func checkPrefix(p string) bool { return p == "" || len(p) <= 60 && prefixRE.MatchString(p) }

// prefixOf: "" when what follows the last slash is not a version.
func prefixOf(tag string) string {
	i := strings.LastIndexByte(tag, '/') + 1
	if _, err := ParseSemver(strings.TrimPrefix(tag[i:], "v")); err != nil {
		return ""
	}
	return tag[:i]
}

// GitHub reads releases. The zero value talks to api.github.com.
type GitHub struct {
	API    string       // tests replace it
	Client *http.Client // and this
	Token  string       // for private repositories; only the API gets it
}

// Release is a published version, and its archive for this machine.
type Release struct {
	Repo    string
	Tag     string
	Page    string
	Version string // of the tag, without prefix nor v; "" when it is not a version

	archive, signature, sums asset
}

type asset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	API    string `json:"url"`    // the only way to those of a private repository
	Digest string `json:"digest"` // "sha256:..."
}

func (g *GitHub) api() string {
	if g.API != "" {
		return g.API
	}
	return "https://api.github.com"
}

// from is where a file of a release is downloaded. The API then sends it on to
// another host, which net/http does not give the token to.
func (g *GitHub) from(a asset) string {
	if g.Token != "" && strings.HasPrefix(a.API, g.api()+"/") {
		return a.API
	}
	return a.URL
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
	if g.Token != "" && strings.HasPrefix(address, g.api()+"/") {
		req.Header.Set("Authorization", "Bearer "+g.Token)
	}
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
		err = errors.New("GitHub ne connaît pas ce dépôt public ou cette version publiée. Pour un dépôt privé, il faut un jeton GitHub, dans la page des catalogues")
		if g.Token != "" {
			err = errors.New("GitHub ne trouve pas ce dépôt, ce fichier ou cette version publiée, ou le jeton GitHub n'a pas le droit de le lire")
		}
	case http.StatusUnauthorized:
		err = errors.New("GitHub refuse le jeton : il est faux, retiré ou expiré")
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

type release struct {
	Tag    string  `json:"tag_name"`
	Page   string  `json:"html_url"`
	Draft  bool    `json:"draft"`
	Pre    bool    `json:"prerelease"`
	Assets []asset `json:"assets"`
}

func (g *GitHub) ask(ctx context.Context, repo, path string, out any) error {
	raw, err := g.small(ctx, g.api()+"/repos/"+repo+path, "application/vnd.github+json", 8<<20)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("réponse de GitHub illisible : %w", err)
	}
	return nil
}

// Release finds a version, the latest one when tag is empty, or the latest
// stable one of a prefix.
func (g *GitHub) Release(ctx context.Context, repo, tag string) (*Release, error) {
	if r, t, ok := ParseGitHub(repo + "@" + tag); !ok || r != repo || t != tag {
		return nil, fmt.Errorf("dépôt %q invalide : attendu propriétaire/dépôt", repo)
	}
	if strings.HasSuffix(tag, "/") {
		rel, err := g.latest(ctx, repo, tag, ChannelStable)
		if rel == nil && err == nil {
			err = fmt.Errorf("%s n'a publié aucune version stable dont l'étiquette commence par %s", repo, tag)
		}
		return rel, err
	}
	path := "/releases/latest"
	if tag != "" {
		path = "/releases/tags/" + url.PathEscape(tag)
	}
	var doc release
	if err := g.ask(ctx, repo, path, &doc); err != nil {
		return nil, err
	}
	return doc.forHere(repo, prefixOf(tag))
}

// Newest finds the highest version for who runs the given one: the betas
// count for a beta, only the stable ones for a stable version. Nil when there
// is none.
func (g *GitHub) Newest(ctx context.Context, repo string, running Semver) (*Release, error) {
	return g.latest(ctx, repo, "", channelOf(running))
}

const (
	releasesPerPage = 100
	maxReleasePages = 5
)

// latest finds the highest version a channel takes, among the last
// releases whose tag has the prefix. Nil when there is none.
func (g *GitHub) latest(ctx context.Context, repo, prefix, channel string) (*Release, error) {
	if channel == ChannelStable && prefix == "" {
		return g.Release(ctx, repo, "")
	}
	if r, t, ok := ParseGitHub(repo); !ok || r != repo || t != "" {
		return nil, fmt.Errorf("dépôt %q invalide : attendu propriétaire/dépôt", repo)
	}
	if !checkPrefix(prefix) {
		return nil, fmt.Errorf("préfixe d'étiquette %q invalide", prefix)
	}
	var list []release
	if prefix == "" {
		if err := g.ask(ctx, repo, "/releases?per_page=30", &list); err != nil {
			return nil, err
		}
	} else { // the last releases may all be those of the others
		for page := 1; page <= maxReleasePages; page++ {
			var more []release
			if err := g.ask(ctx, repo, fmt.Sprintf("/releases?per_page=%d&page=%d", releasesPerPage, page), &more); err != nil {
				return nil, err
			}
			if list = append(list, more...); len(more) < releasesPerPage {
				break
			}
		}
	}
	var best *release
	var high Semver
	for i, r := range list {
		name, ours := strings.CutPrefix(r.Tag, prefix)
		v, err := ParseSemver(strings.TrimPrefix(name, "v"))
		if !ours || err != nil || r.Draft || r.Pre && channel == ChannelStable || !follows(channel, v) || best != nil && v.Compare(high) <= 0 {
			continue
		}
		best, high = &list[i], v
	}
	if best == nil {
		return nil, nil
	}
	return best.forHere(repo, prefix)
}

func (doc release) forHere(repo, prefix string) (*Release, error) {
	var err error
	rel := &Release{Repo: repo, Tag: doc.Tag, Page: doc.Page}
	if v, err := ParseSemver(strings.TrimPrefix(strings.TrimPrefix(doc.Tag, prefix), "v")); err == nil {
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
		raw, err := g.small(ctx, g.from(r.sums), "application/octet-stream", 64<<10)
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
		if o.Signature, err = g.small(ctx, g.from(r.signature), "application/octet-stream", 4096); err != nil {
			return o, nil, err
		}
	}
	body, err := g.get(ctx, g.from(r.archive), "application/octet-stream")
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
	repo, _ := originOf(e)
	return repo
}

// originOf adds the prefix of its tags.
func originOf(e store.Extension) (repo, prefix string) {
	i := slices.IndexFunc(e.Packages, func(p store.ExtensionPackage) bool { return p.Version == e.Version })
	if i < 0 {
		return "", ""
	}
	if strings.HasPrefix(e.Packages[i].Source, githubPrefix) {
		if repo, tag, ok := ParseGitHub(e.Packages[i].Source); ok {
			return repo, prefixOf(tag)
		}
	}
	if m, err := ManifestOf(e, e.Version); err == nil {
		return m.Repository, ""
	}
	return "", ""
}

// ErrNoRepo: no repository to ask for updates.
var ErrNoRepo = errors.New("elle n'indique aucun dépôt GitHub : installe la nouvelle version à partir de son archive")

// Newer returns the latest release of its channel when it is newer than what is
// installed, waiting versions included. Nil: up to date.
func (g *GitHub) Newer(ctx context.Context, e store.Extension) (*Release, error) {
	repo, prefix := originOf(e)
	if repo == "" {
		return nil, ErrNoRepo
	}
	rel, err := g.latest(ctx, repo, prefix, e.Channel)
	if rel == nil || err != nil {
		return nil, err
	}
	there, err := ParseSemver(rel.Version)
	if err != nil {
		return nil, fmt.Errorf("le nom de la dernière version publiée (%s) n'est pas un numéro de version", cut(rel.Tag, 40))
	}
	if !follows(e.Channel, there) { // the author did not mark it as a pre-release
		return nil, fmt.Errorf("la dernière version publiée (%s) n'est pas une version stable. Pour l'avoir quand même, choisis le canal bêta ou développement", rel.Version)
	}
	for _, v := range []string{e.Version, e.Pending} {
		if here, err := ParseSemver(v); err == nil && there.Compare(here) <= 0 {
			return nil, nil
		}
	}
	return rel, nil
}
