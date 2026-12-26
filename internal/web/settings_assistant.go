package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/assistant"
	"github.com/kenyrb974/cairn/internal/settings"
	"github.com/kenyrb974/cairn/internal/store"
)

type providerInfo struct {
	Type, Label, Desc string
	Help              string
	Model             string // proposed at first
}

var providerInfos = []providerInfo{
	{assistant.Compatible, "Un modèle chez toi", "Ollama, vLLM, LM Studio ou tout service au format OpenAI. Avec un modèle installé sur ta machine, rien ne sort de chez toi.",
		"Avec Ollama : http://localhost:11434/v1 sur la même machine que Cairn, https:// ailleurs. Donne-lui assez de contexte (num_ctx), sinon il oublie le début du journal sans le dire. Ses modèles « cloud », eux, envoient le texte hors de chez toi.", ""},
	{assistant.Mistral, "Mistral", "Le service en ligne de Mistral AI, facturé à l'usage.",
		"Crée une clé dans la console de Mistral, et recopie le nom du modèle depuis sa documentation.", "mistral-large-latest"},
	{assistant.Anthropic, "Claude", "Le service en ligne d'Anthropic, facturé à l'usage.",
		"Crée une clé dans la console d'Anthropic. Avec Claude Opus 5.6, Anthropic garde les échanges 30 jours.", "claude-opus-5-6"},
	{assistant.OpenAI, "OpenAI", "Le service en ligne d'OpenAI, facturé à l'usage.",
		"Crée une clé dans la console d'OpenAI, et recopie le nom du modèle depuis sa documentation. Cairn demande à OpenAI de ne pas enregistrer la conversation.", ""},
}

func providerInfoOf(typ string) (providerInfo, bool) {
	i := slices.IndexFunc(providerInfos, func(p providerInfo) bool { return p.Type == typ })
	if i < 0 {
		return providerInfo{}, false
	}
	return providerInfos[i], true
}

// providerName is what the person reads before sending: the brand, or the
// host of an address typed by the administrator.
func providerName(c assistant.Config) string {
	if c.Provider == assistant.Compatible {
		if u, err := url.Parse(c.URL); err == nil {
			return u.Host
		}
	}
	info, _ := providerInfoOf(c.Provider)
	return info.Label
}

func onThisMachine(c assistant.Config) bool {
	u, err := url.Parse(c.URL)
	return err == nil && c.Provider == assistant.Compatible && slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname())
}

type assistantSettingsData struct {
	Providers []providerInfo
	On        *assistant.Config
	Name      string // provider in use
	Self      bool

	Info    providerInfo // form, when a provider is chosen
	In      assistant.Config
	Sizes   []option
	HasKey  bool
	Version int
	Error   string
	Broken  bool // stored, but unreadable
	Budget  aiBudget
	Who     []string
}

func (s *Server) assistantStep() settingsStep {
	st := s.Settings.State()
	step := settingsStep{Label: "Assistant IA", URL: assistantSettings, Icon: "bulb", Tone: "muted", State: "Éteint : aucun texte n'est envoyé à une IA"}
	if st.Assistant != nil {
		step.Tone, step.State = "ok", "Allumé"
	} else if st.AssistantMeta.Key != "" {
		step.Tone, step.State = "bad", "À corriger"
	}
	return step
}

func (s *Server) assistantForm(provider string) assistantSettingsData {
	st := s.Settings.State()
	d := assistantSettingsData{Providers: providerInfos, On: st.Assistant, Version: st.AssistantMeta.Version, Who: rolesWith(store.Write(store.PermAssistant)),
		Broken: st.Assistant == nil && st.AssistantMeta.Key != ""}
	if d.On != nil {
		d.Name, d.Self = providerName(*d.On), onThisMachine(*d.On)
	}
	d.Info, _ = providerInfoOf(provider)
	d.In = assistant.Config{Provider: d.Info.Type, Model: d.Info.Model, MaxChars: settings.AssistantSizes[1], Daily: 50}
	if d.Info.Type == assistant.Compatible {
		d.In.MaxChars = settings.AssistantSizes[0] // small contexts
	}
	if d.On != nil && d.On.Provider == provider {
		d.In, d.HasKey = *d.On, d.On.Key != ""
	}
	return d
}

func (s *Server) renderAssistantSettings(w http.ResponseWriter, r *http.Request, status int, d assistantSettingsData) {
	d.Sizes = nil
	for i, n := range settings.AssistantSizes {
		d.Sizes = append(d.Sizes, option{Value: strconv.Itoa(n), Selected: n == d.In.MaxChars,
			Label: []string{"Courte : 8 000 caractères", "Moyenne : 20 000 caractères", "Longue : 40 000 caractères"}[i]})
	}
	d.In.Key = ""
	s.render(w, r, status, "settings_assistant", s.settingsView(r, "Assistant IA", d))
}

func (s *Server) assistantSettingsPage(w http.ResponseWriter, r *http.Request) {
	d := s.assistantForm(r.URL.Query().Get("fournisseur"))
	if d.On != nil {
		var err error
		if d.Budget, err = s.aiBudget(r.Context(), *d.On); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	s.renderAssistantSettings(w, r, http.StatusOK, d)
}

// formTokens reads a number that may be typed with spaces. An empty field
// is 0, no limit; anything else that is not a number is refused later on.
func formTokens(text string) int {
	text = strings.Join(strings.Fields(text), "")
	if text == "" {
		return 0
	}
	if n, err := strconv.Atoi(text); err == nil && n != 0 {
		return n
	}
	return -1
}

// assistantSettingsSave asks the model for one word, then saves.
func (s *Server) assistantSettingsSave(w http.ResponseWriter, r *http.Request) {
	d := s.assistantForm(r.PostFormValue("fournisseur"))
	if d.Info.Type == "" {
		s.settingsRefused(w, r, settings.ErrProvider.Error(), assistantSettings)
		return
	}
	d.Version = formVersion(r)
	d.In.URL, d.In.Model = r.PostFormValue("url"), r.PostFormValue("model")
	d.In.MaxChars, _ = strconv.Atoi(r.PostFormValue("max_chars"))
	d.In.Daily, _ = strconv.Atoi(r.PostFormValue("daily"))
	d.In.Monthly = formTokens(r.PostFormValue("monthly"))
	refuse := func(msg string) {
		d.Error = msg
		s.renderAssistantSettings(w, r, http.StatusUnprocessableEntity, d)
	}
	key := r.PostFormValue("key")
	cfg, err := s.Settings.PrepareAssistant(d.In, key)
	if err != nil {
		refuse(s.settingError(err))
		return
	}
	if r.PostFormValue("accept") != "1" {
		refuse("Coche la case pour confirmer que tu acceptes l'envoi de ces textes.")
		return
	}
	ctx, cancel := s.detached(r)
	defer cancel()
	actor := viewerOf(r).Name()
	if !s.testLimiter.allow(actor, s.Now()) {
		refuse("Trop de tests à la suite : attends une minute.")
		return
	}
	target := "setting:" + settings.KeyAssistant
	var shown error
	err = s.audited(ctx, actor, "settings.test", target, cfg.Provider+" "+cfg.Model, func() error {
		prompt := assistant.Prompt{User: "Reply with the single word: ok"}
		use, err := s.startAIUse(ctx, cfg, prompt, actor, "", true)
		if err != nil {
			return err
		}
		reply, raw := s.Assistant.Ask(ctx, cfg, prompt)
		s.endAIUse(use, reply, raw)
		if raw != nil {
			s.logAssistant(raw)
		}
		shown = settings.ExplainAssistant(raw)
		return shown
	})
	if err != nil && shown == nil {
		s.fail(w, r, err)
		return
	}
	if shown != nil {
		refuse(shown.Error())
		return
	}
	detail := cfg.Provider + " " + cfg.Model + " " + cfg.URL
	if err := s.audited(ctx, actor, "settings.assistant", target, detail, func() error { return s.Settings.SaveAssistant(ctx, cfg, d.Version, actor) }); err != nil {
		refuse(s.settingError(err))
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Le modèle a répondu : l'assistant est allumé."})
	http.Redirect(w, r, assistantSettings, http.StatusSeeOther)
}

func (s *Server) assistantSettingsOff(w http.ResponseWriter, r *http.Request) {
	s.changeSetting(w, r, "settings.remove", "setting:"+settings.KeyAssistant, "", "Assistant éteint, sa clé est effacée de Cairn.", assistantSettings, false,
		func(ctx context.Context, _ string) error { return s.Settings.Remove(ctx, settings.KeyAssistant) })
}
