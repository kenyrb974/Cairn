// Package s3 lists backup objects in an S3-compatible bucket: Amazon S3,
// Backblaze B2, Wasabi, Cloudflare R2, Scaleway, OVHcloud, MinIO...
// Read-only: ListObjectsV2 (GET ?list-type=2), and GetObject only to put a
// server back from a backup. Give Cairn a key restricted to s3:ListBucket on
// the bucket, with s3:GetObject if you want to restore.
//
// Requests are signed with AWS Signature Version 4 (standard library only).
package s3

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// MaxObjects bounds one listing.
const MaxObjects = 50000

const emptySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// ErrRegion: the bucket is in another region than the one of the settings.
var ErrRegion = errors.New("wrong region")

type Options struct {
	Name, Endpoint, Bucket, Prefix, Region string
	AccessKey, SecretKey                   string
	Virtual                                bool // bucket.endpoint instead of endpoint/bucket
	Link                                   string
	MaxAge                                 time.Duration
}

type Adapter struct {
	o    Options
	base *url.URL // bucket URL
	http *httpx.Client
	now  func() time.Time
}

func New(o Options) (*Adapter, error) {
	u, err := url.Parse(strings.TrimRight(o.Endpoint, "/"))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("s3 %q: invalid url", o.Name)
	}
	if o.Virtual {
		u.Host = o.Bucket + "." + u.Host
		u.Path = "/"
	} else {
		u.Path = "/" + o.Bucket
	}
	if o.Region == "" {
		o.Region = "us-east-1"
	}
	return &Adapter{o: o, base: u, http: httpx.New(nil), now: time.Now}, nil
}

func (a *Adapter) WithClient(c *httpx.Client) *Adapter { a.http = c; return a }
func (a *Adapter) Name() string                        { return a.o.Name }
func (a *Adapter) System() string                      { return "s3" }
func (a *Adapter) Kind() core.Kind                     { return core.KindBackup }
func (a *Adapter) MaxAge() time.Duration               { return a.o.MaxAge }

type listResult struct {
	IsTruncated           bool   `xml:"IsTruncated"`
	NextContinuationToken string `xml:"NextContinuationToken"`
	Contents              []struct {
		Key          string    `xml:"Key"`
		LastModified time.Time `xml:"LastModified"`
		Size         int64     `xml:"Size"`
		StorageClass string    `xml:"StorageClass"`
	} `xml:"Contents"`
}

func (a *Adapter) Collect(ctx context.Context) (*core.Partial, error) {
	p := &core.Partial{}
	token := ""
	for page := 0; ; page++ {
		q := url.Values{"list-type": {"2"}, "max-keys": {"1000"}}
		if a.o.Prefix != "" {
			q.Set("prefix", a.o.Prefix)
		}
		if token != "" {
			q.Set("continuation-token", token)
		}
		u := *a.base
		u.RawQuery = canonicalQuery(q)
		var res listResult
		err := a.http.GetWith(ctx, u.String(), "s3 "+a.o.Bucket+" list", a.sign, func(r io.Reader) error {
			return xml.NewDecoder(r).Decode(&res)
		})
		if wrongRegion(err) {
			return nil, fmt.Errorf("bucket %s: %w: %w", a.o.Bucket, ErrRegion, err)
		}
		if err != nil {
			return nil, fmt.Errorf("bucket %s: %w", a.o.Bucket, err)
		}
		for _, c := range res.Contents {
			if strings.HasSuffix(c.Key, "/") {
				continue // folder marker
			}
			if len(p.Backups) >= MaxObjects {
				return nil, fmt.Errorf("bucket %s: more than %d objects, set a narrower prefix", a.o.Bucket, MaxObjects)
			}
			loc := path.Dir(c.Key)
			if loc == "." {
				loc = ""
			}
			p.Backups = append(p.Backups, core.Backup{
				Ref:       core.SourceRef{System: "s3", Instance: a.o.Name, ID: c.Key},
				Name:      path.Base(c.Key),
				Location:  strings.TrimSuffix(a.o.Bucket+"/"+loc, "/"),
				Size:      c.Size,
				CreatedAt: c.LastModified.UTC(),
				Status:    core.BackupOK,
				Hint:      core.GuessHint(c.Key, a.o.Link),
			})
		}
		if !res.IsTruncated || res.NextContinuationToken == "" {
			return p, nil
		}
		if page > 1000 {
			return nil, fmt.Errorf("bucket %s: too many pages", a.o.Bucket)
		}
		token = res.NextContinuationToken
	}
}

// ErrNoRead: the key may list the bucket, not read what it holds.
var ErrNoRead = errors.New("la clé de ce stockage S3 ne permet pas de lire les fichiers : il lui faut aussi s3:GetObject")

// OpenBackup reads an object, or a part of it.
func (a *Adapter) OpenBackup(ctx context.Context, id string, from, to int64) (core.BackupPart, error) {
	var none core.BackupPart
	if id == "" || !strings.HasPrefix(id, a.o.Prefix) {
		return none, errors.New("not an object of this source")
	}
	u := *a.base
	u.Path = strings.TrimSuffix(u.Path, "/") + "/" + id
	u.RawPath = escapePath(u.Path)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return none, err
	}
	req.Header.Set("Accept-Encoding", "identity") // as it is
	if to > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", from, to-1))
	} else if from > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", from))
	}
	if err := a.sign(req); err != nil {
		return none, err
	}
	// Without the time limit of the other calls: a backup may weigh a lot.
	client := *a.http.HTTP
	client.Timeout = 0
	resp, err := client.Do(req)
	if err != nil {
		return none, err
	}
	part := core.BackupPart{Body: resp.Body, Size: resp.ContentLength}
	partial := resp.StatusCode == http.StatusPartialContent
	if resp.StatusCode == http.StatusOK && req.Header.Get("Range") == "" || partial {
		if partial {
			got, total, _ := strings.Cut(resp.Header.Get("Content-Range"), "/")
			part.Size, err = strconv.ParseInt(total, 10, 64)
			if err != nil || !strings.HasPrefix(got, fmt.Sprintf("bytes %d-", from)) {
				resp.Body.Close()
				return none, errors.New("s3: not the bytes asked")
			}
		}
		part.Mark = fmt.Sprintf("%d %s %s", part.Size, resp.Header.Get("Etag"), resp.Header.Get("Last-Modified"))
		return part, nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusForbidden:
		return none, ErrNoRead
	case http.StatusNotFound:
		return none, core.ErrBackupGone
	}
	return none, fmt.Errorf("bucket %s: %w", a.o.Bucket, &httpx.StatusError{Code: resp.StatusCode, URL: "s3 " + a.o.Bucket, Body: string(body)})
}

// wrongRegion recognises the answers of Amazon S3 and of compatible servers.
func wrongRegion(err error) bool {
	var se *httpx.StatusError
	return errors.As(err, &se) && (strings.Contains(se.Body, "<Code>AuthorizationHeaderMalformed<") || strings.Contains(se.Body, "<Code>PermanentRedirect<"))
}

// sign adds the SigV4 headers to a GET request without body.
func (a *Adapter) sign(req *http.Request) error {
	t := a.now().UTC()
	req.Header.Set("x-amz-date", t.Format("20060102T150405Z"))
	req.Header.Set("x-amz-content-sha256", emptySHA256)
	req.Header.Set("Authorization", authorization(req, a.o.AccessKey, a.o.SecretKey, a.o.Region, t))
	return nil
}

// authorization computes the SigV4 Authorization header of a GET request
// that already carries x-amz-date and x-amz-content-sha256.
func authorization(req *http.Request, accessKey, secretKey, region string, t time.Time) string {
	date := t.Format("20060102")
	scope := date + "/" + region + "/s3/aws4_request"
	host := req.URL.Host
	canonical := strings.Join([]string{
		req.Method,
		escapePath(req.URL.Path),
		canonicalQuery(req.URL.Query()),
		"host:" + host,
		"x-amz-content-sha256:" + req.Header.Get("x-amz-content-sha256"),
		"x-amz-date:" + req.Header.Get("x-amz-date"),
		"",
		"host;x-amz-content-sha256;x-amz-date",
		req.Header.Get("x-amz-content-sha256"),
	}, "\n")
	sum := sha256.Sum256([]byte(canonical))
	toSign := "AWS4-HMAC-SHA256\n" + t.Format("20060102T150405Z") + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
	k := hmacSHA256([]byte("AWS4"+secretKey), date)
	k = hmacSHA256(k, region)
	k = hmacSHA256(k, "s3")
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, toSign))
	return "AWS4-HMAC-SHA256 Credential=" + accessKey + "/" + scope +
		",SignedHeaders=host;x-amz-content-sha256;x-amz-date,Signature=" + sig
}

func hmacSHA256(key []byte, data string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(data))
	return m.Sum(nil)
}

// canonicalQuery sorts and encodes the query as SigV4 requires; the same
// string is sent, so what is signed is exactly what the server sees.
func canonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vs := append([]string(nil), q[k]...)
		sort.Strings(vs)
		for _, v := range vs {
			parts = append(parts, uriEncode(k, true)+"="+uriEncode(v, true))
		}
	}
	return strings.Join(parts, "&")
}

func escapePath(p string) string {
	if p == "" {
		return "/"
	}
	return uriEncode(p, false)
}

// uriEncode keeps only unreserved characters (RFC 3986), and "/" when
// encoding a path.
func uriEncode(s string, encodeSlash bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case 'A' <= c && c <= 'Z', 'a' <= c && c <= 'z', '0' <= c && c <= '9', c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		case c == '/' && !encodeSlash:
			b.WriteByte(c)
		default:
			b.WriteString("%" + strings.ToUpper(strconv.FormatInt(int64(c)|0x100, 16)[1:]))
		}
	}
	return b.String()
}
