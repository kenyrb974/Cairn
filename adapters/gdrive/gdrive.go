// Package gdrive lists backup files in a Google Drive folder with a
// service account. Read-only: scope drive.metadata.readonly, only
// files.list is called; file contents are never downloaded.
//
// Setup: create a service account in Google Cloud, enable the Drive API,
// create a JSON key, then share the backup folder with the service
// account email (Viewer). The JSON key, or the path to it, goes in the
// environment variable named by token_env.
package gdrive

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// Scope is the least privilege that still lists files.
const Scope = "https://www.googleapis.com/auth/drive.metadata.readonly"

// TokenURL is Google's OAuth token endpoint. The key file's token_uri is
// ignored on purpose: a signed assertion is only ever sent here.
const TokenURL = "https://oauth2.googleapis.com/token"

const (
	folderMime = "application/vnd.google-apps.folder"
	// MaxFiles bounds one listing, maxDepth the sub-folder walk.
	MaxFiles = 50000
	maxDepth = 5
)

type Options struct {
	Name, BaseURL, Folder, Drive, Link string
	Key                                string // JSON key, or path to it
	MaxAge                             time.Duration
}

type serviceKey struct {
	Type         string `json:"type"`
	ClientEmail  string `json:"client_email"`
	PrivateKey   string `json:"private_key"`
	PrivateKeyID string `json:"private_key_id"`
}

type Adapter struct {
	o        Options
	base     string
	tokenURL string
	email    string
	keyID    string
	key      *rsa.PrivateKey
	http     *httpx.Client
	now      func() time.Time

	mu      sync.Mutex
	token   string
	expires time.Time
}

func New(o Options) (*Adapter, error) {
	raw := []byte(strings.TrimSpace(o.Key))
	if len(raw) > 0 && raw[0] != '{' {
		b, err := os.ReadFile(string(raw))
		if err != nil {
			return nil, fmt.Errorf("gdrive %q: read key file: %w", o.Name, err)
		}
		raw = b
	}
	var k serviceKey
	if err := json.Unmarshal(raw, &k); err != nil {
		return nil, fmt.Errorf("gdrive %q: key is not a service account JSON key", o.Name)
	}
	if k.Type != "service_account" || k.ClientEmail == "" || k.PrivateKey == "" {
		return nil, fmt.Errorf("gdrive %q: key is not a service account JSON key", o.Name)
	}
	block, _ := pem.Decode([]byte(k.PrivateKey))
	if block == nil {
		return nil, fmt.Errorf("gdrive %q: private_key is not PEM", o.Name)
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		parsed, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	}
	rk, ok := parsed.(*rsa.PrivateKey)
	if err != nil || !ok {
		return nil, fmt.Errorf("gdrive %q: private_key is not an RSA key", o.Name)
	}
	base := strings.TrimRight(o.BaseURL, "/")
	if base == "" {
		base = "https://www.googleapis.com"
	}
	return &Adapter{
		o: o, base: base, tokenURL: TokenURL, email: k.ClientEmail, keyID: k.PrivateKeyID, key: rk,
		http: httpx.New(map[string]string{"Accept": "application/json"}), now: time.Now,
	}, nil
}

func (a *Adapter) WithClient(c *httpx.Client) *Adapter { a.http = c; return a }
func (a *Adapter) WithTokenURL(u string) *Adapter      { a.tokenURL = u; return a }
func (a *Adapter) Name() string                        { return a.o.Name }
func (a *Adapter) System() string                      { return "gdrive" }
func (a *Adapter) Kind() core.Kind                     { return core.KindBackup }
func (a *Adapter) MaxAge() time.Duration               { return a.o.MaxAge }

type file struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	MimeType     string    `json:"mimeType"`
	Size         string    `json:"size"` // int64 as a string
	CreatedTime  time.Time `json:"createdTime"`
	ModifiedTime time.Time `json:"modifiedTime"`
	Trashed      bool      `json:"trashed"`
}

func (a *Adapter) Collect(ctx context.Context) (*core.Partial, error) {
	p := &core.Partial{}
	type dir struct {
		id, path string
		depth    int
	}
	queue := []dir{{id: a.o.Folder}}
	seen := map[string]bool{a.o.Folder: true}
	for len(queue) > 0 {
		d := queue[0]
		queue = queue[1:]
		files, err := a.list(ctx, d.id)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			rel := f.Name
			if d.path != "" {
				rel = d.path + "/" + f.Name
			}
			if f.MimeType == folderMime {
				if d.depth < maxDepth && !seen[f.ID] {
					seen[f.ID] = true
					queue = append(queue, dir{id: f.ID, path: rel, depth: d.depth + 1})
				}
				continue
			}
			if strings.HasPrefix(f.MimeType, "application/vnd.google-apps.") {
				continue // Google Docs, shortcuts: not backup files
			}
			if len(p.Backups) >= MaxFiles {
				return nil, fmt.Errorf("folder %s: more than %d files", a.o.Folder, MaxFiles)
			}
			size, _ := strconv.ParseInt(f.Size, 10, 64)
			when := f.ModifiedTime
			if when.IsZero() {
				when = f.CreatedTime
			}
			p.Backups = append(p.Backups, core.Backup{
				Ref:       core.SourceRef{System: "gdrive", Instance: a.o.Name, ID: f.ID},
				Name:      f.Name,
				Location:  d.path,
				Size:      size,
				CreatedAt: when.UTC(),
				Status:    core.BackupOK,
				Hint:      core.GuessHint(rel, a.o.Link),
			})
		}
	}
	return p, nil
}

// list returns the direct children of a folder, every page.
func (a *Adapter) list(ctx context.Context, folder string) ([]file, error) {
	if strings.ContainsAny(folder, `'\`) {
		return nil, fmt.Errorf("invalid folder id %q", folder)
	}
	var out []file
	pageToken := ""
	for page := 0; ; page++ {
		q := url.Values{
			"q":                         {"'" + folder + "' in parents and trashed = false"},
			"fields":                    {"nextPageToken,files(id,name,mimeType,size,createdTime,modifiedTime,trashed)"},
			"pageSize":                  {"1000"},
			"orderBy":                   {"modifiedTime desc"},
			"supportsAllDrives":         {"true"},
			"includeItemsFromAllDrives": {"true"},
		}
		if a.o.Drive != "" {
			q.Set("corpora", "drive")
			q.Set("driveId", a.o.Drive)
		}
		if pageToken != "" {
			q.Set("pageToken", pageToken)
		}
		var resp struct {
			NextPageToken string `json:"nextPageToken"`
			Files         []file `json:"files"`
		}
		err := a.http.GetWith(ctx, a.base+"/drive/v3/files?"+q.Encode(), "gdrive files.list "+folder, a.authorize, func(r io.Reader) error {
			return json.NewDecoder(r).Decode(&resp)
		})
		if err != nil {
			return nil, fmt.Errorf("folder %s: %w", folder, err)
		}
		out = append(out, resp.Files...)
		if resp.NextPageToken == "" {
			return out, nil
		}
		if page > 1000 {
			return nil, fmt.Errorf("folder %s: too many pages", folder)
		}
		pageToken = resp.NextPageToken
	}
}

func (a *Adapter) authorize(req *http.Request) error {
	tok, err := a.accessToken(req.Context())
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	return nil
}

// accessToken exchanges a signed JWT for a one-hour token, kept until
// five minutes before it expires.
func (a *Adapter) accessToken(ctx context.Context) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	if a.token != "" && now.Before(a.expires.Add(-5*time.Minute)) {
		return a.token, nil
	}
	assertion, err := a.assertion(now)
	if err != nil {
		return "", err
	}
	var resp struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		TokenType   string `json:"token_type"`
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {assertion}}
	if err := a.http.PostFormRead(ctx, a.tokenURL, "(service account token)", form, &resp); err != nil {
		var se *httpx.StatusError
		if errors.As(err, &se) {
			return "", fmt.Errorf("google token: HTTP %d (check the key and that the Drive API is enabled)", se.Code)
		}
		return "", fmt.Errorf("google token: %w", err)
	}
	if resp.AccessToken == "" {
		return "", errors.New("google token: empty access_token")
	}
	a.token = resp.AccessToken
	a.expires = now.Add(time.Duration(resp.ExpiresIn) * time.Second)
	return a.token, nil
}

// assertion builds the RS256 JWT of the service account flow.
func (a *Adapter) assertion(now time.Time) (string, error) {
	header := map[string]string{"alg": "RS256", "typ": "JWT"}
	if a.keyID != "" {
		header["kid"] = a.keyID
	}
	claims := map[string]any{
		"iss":   a.email,
		"scope": Scope,
		"aud":   TokenURL,
		"iat":   now.Unix(),
		"exp":   now.Add(time.Hour).Unix(),
	}
	h, _ := json.Marshal(header)
	c, _ := json.Marshal(claims)
	enc := base64.RawURLEncoding
	signing := enc.EncodeToString(h) + "." + enc.EncodeToString(c)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, a.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + enc.EncodeToString(sig), nil
}
