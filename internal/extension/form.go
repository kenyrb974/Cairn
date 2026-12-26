package extension

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Forms of the extensions. The extension describes one, Cairn draws it and
// checks what comes back before the extension sees it.

const (
	maxFields  = 30
	maxOptions = 200
	maxInput   = 500
)

var fieldTypes = []string{protocol.FieldText, protocol.FieldTextarea, protocol.FieldNumber, protocol.FieldDate, protocol.FieldCheckbox, protocol.FieldSelect, protocol.FieldHidden}

func checkForm(f *protocol.Form) error {
	if !keyRE.MatchString(f.Name) {
		return errors.New("nom invalide")
	}
	if len(f.Fields) > maxFields {
		return fmt.Errorf("%d champs au plus", maxFields)
	}
	f.Confirm = cut(f.Confirm, 300)
	if f.Button = cut(f.Button, 60); f.Button == "" {
		return errors.New("il manque le texte du bouton")
	}
	seen := map[string]bool{}
	for i := range f.Fields {
		x := &f.Fields[i]
		if !keyRE.MatchString(x.Name) || seen[x.Name] {
			return fmt.Errorf("champ %q : nom invalide, ou déjà pris", cut(x.Name, 40))
		}
		seen[x.Name] = true
		if !slices.Contains(fieldTypes, x.Type) {
			return fmt.Errorf("champ %q : type %q inconnu", x.Name, cut(x.Type, 40))
		}
		if x.Label = cut(x.Label, 120); x.Label == "" && x.Type != protocol.FieldHidden {
			return fmt.Errorf("champ %q : il manque son nom affiché", x.Name)
		}
		x.Help, x.Value = cut(x.Help, 300), cut(x.Value, inputMax(x.Type))
		if (x.Type == protocol.FieldSelect) != (len(x.Options) > 0) || len(x.Options) > maxOptions {
			return fmt.Errorf("champ %q : 1 à %d choix pour une liste, aucun ailleurs", x.Name, maxOptions)
		}
		for j := range x.Options {
			if len(x.Options[j].Value) > maxInput {
				return fmt.Errorf("champ %q : choix trop long", x.Name)
			}
			x.Options[j].Label = cut(x.Options[j].Label, 120)
		}
	}
	return nil
}

func inputMax(typ string) int {
	if typ == protocol.FieldTextarea {
		return maxText
	}
	return maxInput
}

// FormOf finds a form of a page.
func FormOf(v *protocol.View, name string) *protocol.Form {
	for _, b := range v.Blocks {
		if b.Type == "form" && b.Form.Name == name {
			return b.Form
		}
	}
	return nil
}

// ReadForm takes the value of each field of f, and only those. It keeps what
// was typed in the form, to show it again, and returns the errors by field.
func ReadForm(f *protocol.Form, get func(name string) string) (values, problems map[string]string) {
	values, problems = map[string]string{}, map[string]string{}
	for i := range f.Fields {
		x := &f.Fields[i]
		if x.Type == protocol.FieldHidden {
			values[x.Name] = x.Value // of the page, drawn again just before
			continue
		}
		v := strings.ReplaceAll(get(x.Name), "\r\n", "\n")
		if x.Type != protocol.FieldTextarea {
			v = strings.TrimSpace(v)
		}
		if x.Type == protocol.FieldCheckbox && v != "" {
			v = "true"
		}
		if problem := checkInput(x, v); problem != "" {
			problems[x.Name] = problem
		}
		values[x.Name], x.Value = v, v
	}
	return values, problems
}

func checkInput(x *protocol.Field, v string) string {
	if strings.TrimSpace(v) == "" {
		if x.Required {
			return "Ce champ est obligatoire."
		}
		return ""
	}
	if !utf8.ValidString(v) || utf8.RuneCountInString(v) > inputMax(x.Type) {
		return "Ce texte est trop long, ou illisible."
	}
	switch x.Type {
	case protocol.FieldNumber:
		if n, err := strconv.ParseFloat(v, 64); err != nil || n-n != 0 { // neither infinite nor NaN
			return "Écris un nombre."
		}
	case protocol.FieldDate:
		if _, err := time.Parse(time.DateOnly, v); err != nil {
			return "Écris une date."
		}
	case protocol.FieldSelect:
		if !slices.ContainsFunc(x.Options, func(o protocol.Option) bool { return o.Value == v }) {
			return "Choisis dans la liste."
		}
	}
	return ""
}

// Submit gives the extension what ReadForm accepted. Once: the extension may
// have done its work even when the answer does not come.
func (s *Supervisor) Submit(ctx context.Context, id string, f *protocol.Form, p protocol.FormParams) (*protocol.FormResult, error) {
	ses := s.session(id)
	if ses == nil {
		return nil, ErrNotRunning
	}
	if !ses.can(PermPage) || !ses.can(PermForm) {
		return nil, fmt.Errorf("permission %s absente", PermForm)
	}
	c, cancel := context.WithTimeout(ctx, s.Timing.Call)
	defer cancel()
	var r protocol.FormResult
	if err := ses.conn.call(c, protocol.MethodForm, p, &r); err != nil {
		return nil, err
	}
	r.Message = cut(r.Message, 300)
	if !slices.Contains([]string{"", "ok", "warn", "error"}, r.Tone) {
		return nil, fmt.Errorf("ton %q inconnu", cut(r.Tone, 40))
	}
	if r.Path != nil {
		if err := checkLink(*r.Path); err != nil {
			return nil, err
		}
	}
	for name, text := range r.Errors {
		if !slices.ContainsFunc(f.Fields, func(x protocol.Field) bool { return x.Name == name }) {
			return nil, fmt.Errorf("erreur sur un champ %q qui n'existe pas", cut(name, 40))
		}
		r.Errors[name] = cut(text, 300)
	}
	return &r, nil
}
