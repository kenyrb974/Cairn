package settings

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/assistant"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/store"
)

// KeyAssistant holds the AI provider. Without it, the assistant is off:
// there is no default, and no file sets it.
const KeyAssistant = "assistant"

var (
	ErrProvider   = UserError("Choisis un fournisseur dans la liste.")
	ErrModel      = UserError("Il manque le nom du modèle, tel que le fournisseur l'écrit.")
	ErrMaxChars   = UserError("Choisis une taille maximale dans la liste.")
	ErrDaily      = UserError("Nombre de demandes par jour invalide : écris un nombre entre 1 et 1000.")
	ErrMonthly    = UserError("Budget de jetons invalide : écris un nombre entre 1 000 et 1 000 000 000, ou laisse vide pour ne pas mettre de limite.")
	errAINotFound = UserError("L'adresse répond, mais refuse la demande : vérifie le nom du modèle, et l'adresse si tu l'as saisie.")
	errAIQuota    = UserError("Le fournisseur refuse pour l'instant : trop de demandes, ou plus de crédit sur ton compte.")
	errAITooLong  = UserError("La demande est trop longue pour ce modèle : baisse la taille maximale dans les réglages, ou colle un extrait plus court.")
	errAIDenied   = UserError("Le fournisseur refuse la clé : vérifie qu'elle est complète, active, et qu'elle a accès à ce modèle.")
	errAIRefused  = UserError("Le modèle a refusé de répondre à cette demande.")
	errAICut      = UserError("La réponse a été coupée avant la fin : colle un extrait plus court, ou choisis un autre modèle.")
	errAIEmpty    = UserError("Le modèle a renvoyé une réponse vide. Réessaie, ou choisis un autre modèle.")
	errAISlow     = UserError("Le modèle n'a pas répondu à temps.")
	errAIStopped  = UserError("La demande a été interrompue : Cairn s'arrêtait.")
)

// AssistantSizes are the choices for the longest text sent.
var AssistantSizes = []int{8000, 20000, 40000}

const maxModelName = 200

// readAssistant fills the state; a setting that cannot be read leaves the
// assistant off.
func (m *Manager) readAssistant(st *State, v store.Setting) error {
	st.AssistantMeta = v
	sec, err := m.open(v)
	if err != nil {
		return err
	}
	var c assistant.Config
	if err := json.Unmarshal([]byte(v.Value), &c); err != nil {
		return err
	}
	c.Key = sec["key"]
	st.Assistant = &c
	return nil
}

// PrepareAssistant checks a form and returns the settings ready to be
// tested or saved. An empty key keeps the stored one, for the same
// provider at the same address only.
func (m *Manager) PrepareAssistant(in assistant.Config, key string) (assistant.Config, error) {
	var none assistant.Config
	in.Model, in.URL, key = strings.TrimSpace(in.Model), strings.TrimSpace(in.URL), strings.TrimSpace(key)
	switch {
	case !slices.Contains(assistant.Providers, in.Provider):
		return none, ErrProvider
	case in.Model == "" || len(in.Model) > maxModelName || !printable(in.Model):
		return none, ErrModel
	case !slices.Contains(AssistantSizes, in.MaxChars):
		return none, ErrMaxChars
	case in.Daily < 1 || in.Daily > 1000:
		return none, ErrDaily
	case in.Monthly != 0 && (in.Monthly < 1000 || in.Monthly > 1_000_000_000):
		return none, ErrMonthly
	case !printable(key):
		return none, ErrSecretChars
	}
	if assistant.FixedURL(in.Provider) {
		in.URL = ""
	} else {
		in.URL = strings.TrimRight(strings.TrimSuffix(strings.TrimRight(in.URL, "/"), "/chat/completions"), "/")
		if err := checkAddress(in.URL); err != nil {
			return none, err
		}
	}
	if old := m.State().Assistant; key == "" && old != nil && old.Key != "" && old.Provider == in.Provider {
		if in.URL != old.URL && !sameTarget(in.URL, old.URL) {
			return none, ErrSecretAgain
		}
		key = old.Key
	}
	if key == "" && in.Provider != assistant.Compatible {
		return none, ErrSecret
	}
	in.Key = key
	return in, nil
}

// SaveAssistant stores what PrepareAssistant returned.
func (m *Manager) SaveAssistant(ctx context.Context, c assistant.Config, version int, by string) error {
	var sec secrets
	if c.Key != "" {
		sec = secrets{"key": c.Key}
	}
	return m.save(ctx, KeyAssistant, c, sec, version, by)
}

// ExplainAssistant turns the error of a request into a sentence. What the
// provider wrote is never shown: it may repeat the request or the key.
func ExplainAssistant(err error) error {
	var status *httpx.StatusError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, assistant.ErrRefused):
		return errAIRefused
	case errors.Is(err, assistant.ErrCut):
		return errAICut
	case errors.Is(err, assistant.ErrEmpty):
		return errAIEmpty
	case errors.Is(err, context.Canceled):
		return errAIStopped
	case errors.As(err, &status):
		switch status.Code {
		case 401, 403:
			return errAIDenied
		case 402, 429:
			return errAIQuota
		case 413:
			return errAITooLong
		case 400, 404, 405, 422:
			return errAINotFound
		}
	}
	if e := Explain(err); e != errSlow {
		return e
	}
	return errAISlow
}
