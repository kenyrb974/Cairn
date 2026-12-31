package web

import (
	"strings"
	"testing"
)

// The pages are made when asked for: a mistake in one of them must be
// found here.
func TestEveryTemplate(t *testing.T) {
	s, _ := demoServer(t)
	handler(t, s)
	if len(s.pages) < 100 {
		t.Fatalf("%d pages", len(s.pages))
	}
	for key := range s.pages {
		lang, name, _ := strings.Cut(key, "/")
		if page, err := s.page(lang, name); err != nil || page == nil {
			t.Errorf("%s: %v", key, err)
		}
	}
	if _, err := s.page("fr", "nothing"); err == nil {
		t.Error("a page that does not exist")
	}
}
