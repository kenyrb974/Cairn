package portal

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every French text has its English, with the same values in it.
func TestEnglish(t *testing.T) {
	verbs := regexp.MustCompile(`%[a-z]`)
	for fr, en := range english {
		if en == "" || strings.Join(verbs.FindAllString(fr, -1), "") != strings.Join(verbs.FindAllString(en, -1), "") {
			t.Errorf("%q: %q", fr, en)
		}
	}
	used := map[string]bool{}
	collect := func(files string, patterns ...string) {
		list, err := filepath.Glob(files)
		if err != nil || len(list) == 0 {
			t.Fatalf("%s: %v", files, err)
		}
		for _, f := range list {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range patterns {
				for _, m := range regexp.MustCompile(p).FindAllStringSubmatch(string(src), -1) {
					used[m[1]] = true
				}
			}
		}
	}
	collect("templates/*.html", `\bt "([^"]+)"`)
	collect("*.go", `(?:Title|Desc|Text|Data): "([^"]+)"`, `[^\w.]m\("([^"]+)"`, `errors\.New\("([A-ZÉ0-9][^"]*)"`,
		`Status\w+: "([A-ZÉ][^"]*)"`, `Sec\w+:\s+"([^"]+)"`, `(?:refuse|retry)\(http\.\w+, "([^"]+)"`, `restart\("([^"]+)"`, `, v, "([^"]+)"\)`, `return "([A-ZÉ][^"]+)"`, `http\.Status\w+, "([A-ZÉ][^"]*)", "`, `http\.Status\w+, "[A-ZÉ][^"]*", "([^"]+)"`,
		`const title, text = "([^"]+)"`, `const title, text = "[^"]+", "([^"]+)"`)
	collect("../tenant/store.go", `errors\.New\("([^"]+)"`)
	for _, l := range mailLabels {
		used[l] = true
	}
	for _, item := range menu {
		used[item.Label] = true
	}
	for _, c := range (look{}).Modes() {
		used[c.Label] = true
	}
	for text := range used {
		if english[text] == "" {
			t.Errorf("no English for %q", text)
		}
	}
	if len(used) < 150 {
		t.Errorf("only %d texts found: the patterns no longer match the code", len(used))
	}
}

func TestLanguage(t *testing.T) {
	b := newBench(t)
	v := b.as("alice")
	accept := func(l string) string {
		_, body, _ := v.do("GET", "/services", nil, func(r *http.Request) { r.Header.Set("Accept-Language", l) })
		return body
	}
	contains(t, "en", accept("en-US,en;q=0.9,fr;q=0.8"), `lang="en"`, "My services", "Suspended")
	contains(t, "de", accept("de"), `lang="fr"`, "Mes services")
	v.get("/langue/en?next=/services")
	contains(t, "chosen", accept("fr"), "My services")
	french := regexp.MustCompile(`[éèàêç]`)
	for _, p := range pages {
		_, body, _ := v.get(p)
		body = strings.NewReplacer("Français", "", "Chez Hébergeur", "").Replace(body)
		if i := french.FindStringIndex(body); i != nil {
			t.Errorf("%s: French left: %s", p, body[max(0, i[0]-60):min(len(body), i[1]+40)])
		}
	}
	if _, _, at := v.get("/langue/fr?next=//evil.example"); at != "/services" {
		t.Errorf("language change leads to %s", at)
	}
}
