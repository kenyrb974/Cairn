package tenant

import (
	"strings"
	"testing"
)

// Cairn's own texts obey the rules given to the hoster, and lose no word.
func TestOwnLetters(t *testing.T) {
	for _, k := range Letters {
		for _, lang := range LetterLangs {
			l := k.Own(lang)
			c := CustomLetter{Kind: k.ID, Lang: lang, Subject: l.Subject, Text: l.Text}
			if err := c.Check(); err != nil || c.Text != l.Text {
				t.Errorf("%s, %s: %v", k.ID, lang, err)
			}
			p := k.Example(l, "Ma console")
			if letterMark.MatchString(p.Subject + p.Text) {
				t.Errorf("%s, %s: a word is left: %q", k.ID, lang, p)
			}
			for _, v := range k.Vars[1:] {
				if v.Example == "" || v.Help == "" || !strings.Contains(p.Text, v.Example) {
					t.Errorf("%s, %s: %s", k.ID, lang, v.Word)
				}
			}
		}
	}
}

func TestCustomLetter(t *testing.T) {
	good := CustomLetter{Kind: LetterReset, Lang: "fr", Subject: " Mot de passe chez {nom} ", Text: "Bonjour,\r\n\r\n{lien}\r\n"}
	if err := good.Check(); err != nil || good.Subject != "Mot de passe chez {nom}" || good.Text != "Bonjour,\n\n{lien}\n" {
		t.Fatalf("%+v, %v", good, err)
	}
	for name, change := range map[string]func(*CustomLetter){
		"kind":            func(c *CustomLetter) { c.Kind = "x" },
		"language":        func(c *CustomLetter) { c.Lang = "de" },
		"no subject":      func(c *CustomLetter) { c.Subject = " " },
		"two lines":       func(c *CustomLetter) { c.Subject = "a\nBcc: b@example.net" },
		"long":            func(c *CustomLetter) { c.Text += strings.Repeat("a", 5000) },
		"unknown word":    func(c *CustomLetter) { c.Text += "{prenom}" },
		"no link":         func(c *CustomLetter) { c.Text = "Bonjour" },
		"link in subject": func(c *CustomLetter) { c.Subject = "{lien}" },
		"invisible":       func(c *CustomLetter) { c.Text += "\x00" },
	} {
		bad := good
		change(&bad)
		if bad.Check() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := CleanLetters([]CustomLetter{good, good}); err == nil {
		t.Error("twice the same: accepted")
	}

	s := Settings{Letters: []CustomLetter{good}}
	l := s.Letter(LetterReset, "fr", "Chez {lien}", map[string]string{"lien": "https://a.example/{nom}"})
	if l.Subject != "Mot de passe chez Chez {lien}" || l.Text != "Bonjour,\n\nhttps://a.example/{nom}\n" {
		t.Errorf("a value is replaced again: %q", l)
	}
	if l, own := s.LetterText(LetterReset, "en"); own || !strings.HasPrefix(l.Text, "Hello") {
		t.Errorf("the other language: %q", l)
	}
	if l, own := s.LetterText(LetterReset, ""); !own || l.Subject != good.Subject {
		t.Errorf("no language known: %q", l)
	}

	// A distribution gives a start; the console wins.
	other := good
	other.Subject = "Autre"
	d := Defaults{Letters: []CustomLetter{other}}
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if l, _ := (Settings{}).With(d).LetterText(LetterReset, "fr"); l.Subject != "Autre" {
		t.Errorf("distribution: %q", l)
	}
	if l, _ := s.With(d).LetterText(LetterReset, "fr"); l.Subject != good.Subject {
		t.Errorf("console: %q", l)
	}
	if left := (Settings{}).With(d).Without(d); len(left.Letters) != 0 {
		t.Errorf("not a choice: %+v", left.Letters)
	}
	d.Letters[0].Text = "x"
	if d.Validate() == nil {
		t.Error("distribution without the link: accepted")
	}
}
