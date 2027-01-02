package sdk

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"
)

// Texts holds the translations of an extension: one file per language, such
// as en.json, where a text of the program leads to its translation:
//
//	{"Serveurs": "Servers", "%d suspendus": "%d suspended"}
//
// Embed the folder, and every function may use it at the same time:
//
//	//go:embed lang
//	var files embed.FS
//	var texts = sdk.MustTexts(files, "lang")
//
//	tr := texts.In(p.Lang)
//	tr("%d suspendus", n)
type Texts struct {
	langs map[string]map[string]string

	mu   sync.Mutex
	told map[string]bool // what is missing, said once
}

// maxTold: a text made of data would otherwise be new each time.
const maxTold = 200

// ReadTexts reads the files of a folder.
func ReadTexts(fsys fs.FS, dir string) (*Texts, error) {
	names, err := fs.Glob(fsys, path.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("no translation in %s", dir)
	}
	t := &Texts{langs: map[string]map[string]string{}, told: map[string]bool{}}
	for _, name := range names {
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, err
		}
		var texts map[string]string
		if err := json.Unmarshal(raw, &texts); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		t.langs[strings.TrimSuffix(path.Base(name), ".json")] = texts
	}
	return t, nil
}

// MustTexts is ReadTexts for a variable of the program: it stops on a file it
// cannot read.
func MustTexts(fsys fs.FS, dir string) *Texts {
	t, err := ReadTexts(fsys, dir)
	if err != nil {
		panic(err)
	}
	return t
}

// In returns what translates into a language. With args, the text is a format
// of fmt.Sprintf; a translation may change their order with %[2]s.
//
// A text without a translation stays as written, and the journal says so once.
// A language without a file is the one the program is written in.
func (t *Texts) In(lang string) func(text string, args ...any) string {
	texts, known := t.langs[lang]
	return func(text string, args ...any) string {
		out, ok := texts[text]
		if !ok || out == "" {
			if known {
				t.tell(lang, text, "no translation")
			}
			return format(text, args)
		}
		got := format(out, args)
		if len(args) > 0 && strings.Contains(got, "%!") {
			// Maybe a value of args, or else the translation is wrong.
			if plain := format(text, args); !strings.Contains(plain, "%!") {
				t.tell(lang, text, "the translation does not take the same values")
				return plain
			}
		}
		return got
	}
}

func format(text string, args []any) string {
	if len(args) == 0 {
		return text
	}
	return fmt.Sprintf(text, args...)
}

func (t *Texts) tell(lang, text, what string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if key := lang + " " + text; !t.told[key] && len(t.told) < maxTold {
		t.told[key] = true
		fmt.Fprintf(os.Stderr, "%s.json: %s: %q\n", lang, what, text)
	}
}
