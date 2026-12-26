package extension

import (
	"fmt"
	"maps"
	"slices"
)

// maxLangs: the console speaks two languages; the others wait for it.
const maxLangs = 20

// In returns the manifest with its texts in a language. What has no
// translation stays as written.
func (m *Manifest) In(lang string) *Manifest {
	out, _ := m.translated(m.Translations[lang])
	return out
}

// translated also tells which texts were not found.
func (m *Manifest) translated(texts map[string]string) (*Manifest, []string) {
	if len(texts) == 0 {
		return m, nil
	}
	left := maps.Clone(texts)
	tr := func(s *string) {
		if t, ok := texts[*s]; ok {
			delete(left, *s)
			*s = t
		}
	}
	out := *m
	tr(&out.Name)
	tr(&out.Description)
	out.Config = slices.Clone(m.Config)
	for i := range out.Config {
		tr(&out.Config[i].Label)
		tr(&out.Config[i].Help)
	}
	out.Webhooks = slices.Clone(m.Webhooks)
	for i := range out.Webhooks {
		tr(&out.Webhooks[i].Label)
	}
	out.Jobs = slices.Clone(m.Jobs)
	for i := range out.Jobs {
		tr(&out.Jobs[i].Label)
	}
	out.Commands = slices.Clone(m.Commands)
	for i := range out.Commands {
		tr(&out.Commands[i].Label)
	}
	out.Themes = slices.Clone(m.Themes)
	for i := range out.Themes {
		tr(&out.Themes[i].Label)
		tr(&out.Themes[i].Description)
	}
	out.Identity = slices.Clone(m.Identity)
	for i := range out.Identity {
		tr(&out.Identity[i].Label)
		tr(&out.Identity[i].Help)
	}
	out.Conflicts = slices.Clone(m.Conflicts)
	for i := range out.Conflicts {
		tr(&out.Conflicts[i].Reason)
	}
	out.Rights = slices.Clone(m.Rights)
	for i := range out.Rights {
		tr(&out.Rights[i].Label)
		tr(&out.Rights[i].Help)
	}
	if m.UI != nil {
		ui := *m.UI
		tr(&ui.Menu)
		tr(&ui.Widget)
		tr(&ui.Portal)
		tr(&ui.PortalWidget)
		ui.Widgets = slices.Clone(ui.Widgets)
		for i := range ui.Widgets {
			tr(&ui.Widgets[i].Label)
		}
		ui.Pages = slices.Clone(ui.Pages)
		for i := range ui.Pages {
			tr(&ui.Pages[i].Label)
		}
		ui.PortalPages = slices.Clone(ui.PortalPages)
		for i := range ui.PortalPages {
			tr(&ui.PortalPages[i].Label)
		}
		out.UI = &ui
	}
	return &out, slices.Sorted(maps.Keys(left))
}

// checkTranslations holds the translated texts to the rules of the others.
func (m *Manifest) checkTranslations() []error {
	var errs []error
	if len(m.Translations) > maxLangs {
		return []error{fmt.Errorf("translations : %d langues au plus", maxLangs)}
	}
	for _, lang := range slices.Sorted(maps.Keys(m.Translations)) {
		if !langRE.MatchString(lang) {
			errs = append(errs, fmt.Errorf("translations : langue %q, attendu deux lettres comme \"en\"", lang))
			continue
		}
		t, unused := m.translated(m.Translations[lang])
		for _, s := range unused {
			errs = append(errs, fmt.Errorf("translations.%s : le texte %q n'est pas dans le manifeste", lang, cut(s, 60)))
		}
		if t == m {
			continue
		}
		t.Translations = nil
		if err := t.Validate(); err != nil {
			errs = append(errs, fmt.Errorf("translations.%s : %w", lang, err))
		}
	}
	return errs
}
