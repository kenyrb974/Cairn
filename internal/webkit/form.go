package webkit

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Forms described by an extension, checked by package extension.

const (
	MaxInput = 500
	MaxText  = 4000 // of a textarea
)

// InputMax is the longest value of a field, in characters.
func InputMax(typ string) int {
	if typ == protocol.FieldTextarea {
		return MaxText
	}
	return MaxInput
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
	if !utf8.ValidString(v) || utf8.RuneCountInString(v) > InputMax(x.Type) {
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

// CopyForms gives v its own forms: ReadForm writes in them.
func CopyForms(v protocol.View) protocol.View {
	v.Blocks = slices.Clone(v.Blocks)
	for i, b := range v.Blocks {
		if b.Form != nil {
			f := *b.Form
			f.Fields = slices.Clone(f.Fields)
			v.Blocks[i].Form = &f
		}
	}
	return v
}
