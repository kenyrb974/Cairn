package web

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/settings"
)

// adminPath is where the console also answers, for a host name shared with
// the customer portal: the reverse proxy sends /admin here, untouched, and
// everything else to the portal. Pages are written for the root; what leads
// back to them (links, redirects, cookies) is adapted on the way out.
const adminPath = settings.ConsolePath

type mountKey struct{}

// mountOf is "/admin" for a request that came that way, "" at the root.
func mountOf(r *http.Request) string {
	m, _ := r.Context().Value(mountKey{}).(string)
	return m
}

func mounted(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == adminPath {
			to := url.URL{Path: adminPath + "/", RawQuery: r.URL.RawQuery}
			http.Redirect(w, r, to.String(), http.StatusPermanentRedirect)
			return
		}
		if !strings.HasPrefix(r.URL.Path, adminPath+"/") || r.URL.RawPath != "" && !strings.HasPrefix(r.URL.RawPath, adminPath+"/") {
			next.ServeHTTP(w, r)
			return
		}
		in := r.WithContext(context.WithValue(r.Context(), mountKey{}, adminPath))
		u := *r.URL
		u.Path, u.RawPath = strings.TrimPrefix(u.Path, adminPath), strings.TrimPrefix(u.RawPath, adminPath)
		in.URL = &u
		out := &mountWriter{ResponseWriter: w, api: strings.HasPrefix(u.Path, "/api/")}
		next.ServeHTTP(out, in)
		out.finish()
	})
}

// mountWriter holds a page until it is whole, then puts the prefix on its
// local addresses. Files and exports go straight through.
type mountWriter struct {
	http.ResponseWriter
	started bool
	api     bool // its answers describe other systems, not pages
	status  int
	rewrite *regexp.Regexp // nil: straight through
	buf     bytes.Buffer
}

// A quote inside a text is escaped by html/template and by JSON: only real
// attributes and fields match. "//" is another site.
var (
	pageLinks = regexp.MustCompile(`((?:\s(?:href|src|action|formaction)="|content="0;url=)/)([^/]|$)`)
	jsonLinks = regexp.MustCompile(`("url":"/)([^/]|$)`)
)

func (w *mountWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *mountWriter) WriteHeader(status int) {
	if w.started {
		return
	}
	w.started, w.status = true, status
	h := w.Header()
	if to := h.Get("Location"); strings.HasPrefix(to, "/") && !strings.HasPrefix(to, "//") {
		h.Set("Location", adminPath+to)
	}
	// The portal, on the same name, must not receive the console's cookies.
	for i, c := range h["Set-Cookie"] {
		h["Set-Cookie"][i] = strings.Replace(c, "; Path=/", "; Path="+adminPath+"/", 1)
	}
	switch typ := h.Get("Content-Type"); {
	case strings.HasPrefix(typ, "text/html"):
		w.rewrite = pageLinks
	case strings.HasPrefix(typ, "application/json") && !w.api:
		w.rewrite = jsonLinks
	default:
		w.ResponseWriter.WriteHeader(status)
	}
}

func (w *mountWriter) Write(b []byte) (int, error) {
	if !w.started {
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", http.DetectContentType(b))
		}
		w.WriteHeader(http.StatusOK)
	}
	if w.rewrite != nil {
		return w.buf.Write(b)
	}
	return w.ResponseWriter.Write(b)
}

func (w *mountWriter) finish() {
	if !w.started {
		w.WriteHeader(http.StatusOK)
	}
	if w.rewrite == nil {
		return
	}
	page := w.rewrite.ReplaceAllFunc(w.buf.Bytes(), func(m []byte) []byte {
		i := bytes.LastIndexByte(m[:len(m)-1], '/')
		if m[len(m)-1] == '/' {
			i = len(m) - 1
		}
		return append(append(append([]byte{}, m[:i]...), adminPath...), m[i:]...)
	})
	if w.Header().Get("Content-Length") != "" {
		w.Header().Set("Content-Length", strconv.Itoa(len(page)))
	}
	w.ResponseWriter.WriteHeader(w.status)
	w.ResponseWriter.Write(page)
}
