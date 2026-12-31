package tenant

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Letter is an e-mail to a customer, in plain text. Whatever comes from
// elsewhere (names, titles) is only ever text in it.
type Letter struct{ Subject, Text string }

// The letters the portal sends.
const (
	LetterInvite   = "invite"
	LetterReset    = "reset"
	LetterExternal = "external" // a forgotten password, for an account that has none
	LetterNews     = "news"
	LetterSignIn   = "signin"
)

// LetterLangs are the languages customers are written to.
var LetterLangs = []string{"fr", "en"}

// LetterKind says what a letter is for and what may be written in it.
type LetterKind struct {
	ID, Label string
	Vars      []LetterVar
	texts     map[string]Letter // Cairn's own, by language
}

// LetterVar is a {word} replaced when the letter is sent.
type LetterVar struct {
	Word, Help string
	Needed     bool // the letter is useless without it
	Example    string
}

func (v LetterVar) Mark() string { return "{" + v.Word + "}" }

var varName = LetterVar{Word: "nom", Help: "Le nom de ton espace client"}

var Letters = []LetterKind{
	{LetterInvite, "Invitation", []LetterVar{varName,
		{Word: "lien", Help: "Le lien qui crée l'accès", Needed: true, Example: "https://clients.example.com/invitation/abc123"},
		{Word: "fin", Help: "Le dernier jour où ce lien marche", Example: "31/12/2026"}},
		map[string]Letter{
			"fr": {"Votre accès à {nom}", "Bonjour,\n\nVoici une invitation à l'espace client de {nom}. Suivez ce lien pour créer votre accès :\n\n{lien}\n\nIl sert une fois, jusqu'au {fin}. Si vous n'attendiez pas ce message, ignorez-le.\n"},
			"en": {"Your access to {nom}", "Hello,\n\nYou are invited to the customer area of {nom}. Open this link to create your access:\n\n{lien}\n\nIt works once, until {fin}. If you were not expecting this message, ignore it.\n"},
		}},
	{LetterReset, "Mot de passe oublié", []LetterVar{varName,
		{Word: "lien", Help: "Le lien pour choisir un mot de passe, valable une heure", Needed: true, Example: "https://clients.example.com/nouveau-mot-de-passe/abc123"}},
		map[string]Letter{
			"fr": {"Nouveau mot de passe pour {nom}", "Bonjour,\n\nUn nouveau mot de passe a été demandé pour votre accès à {nom}. Si c'est vous, choisissez-le ici, dans l'heure :\n\n{lien}\n\nSinon, ignorez ce message : votre mot de passe ne change pas.\n"},
			"en": {"New password for {nom}", "Hello,\n\nSomeone asked for a new password for your access to {nom}. If it was you, choose it here, within the hour:\n\n{lien}\n\nOtherwise, ignore this message: your password does not change.\n"},
		}},
	{LetterExternal, "Mot de passe oublié, pour un compte qui se connecte par un service externe", []LetterVar{varName,
		{Word: "lien", Help: "La page de connexion", Needed: true, Example: "https://clients.example.com/connexion"}},
		map[string]Letter{
			"fr": {"Connexion à {nom}", "Bonjour,\n\nUn nouveau mot de passe a été demandé pour votre accès à {nom}. Il n'en a pas : connectez-vous avec le service externe que vous utilisez, depuis cette page :\n\n{lien}\n\nSi ce n'est pas vous, ignorez ce message.\n"},
			"en": {"Signing in to {nom}", "Hello,\n\nSomeone asked for a new password for your access to {nom}. It has none: sign in with the external service you use, from this page:\n\n{lien}\n\nIf it was not you, ignore this message.\n"},
		}},
	{LetterNews, "Du nouveau", []LetterVar{varName,
		{Word: "nouveautes", Help: "La liste de ce qui est nouveau, une ligne chacune", Needed: true, Example: "- Serveur Minecraft est suspendu.\n- Serveur web : échéance le 31/12/2026."},
		{Word: "lien", Help: "La page Mes notifications", Example: "https://clients.example.com/notifications"},
		{Word: "compte", Help: "La page où ne plus recevoir ces messages", Needed: true, Example: "https://clients.example.com/compte"}},
		map[string]Letter{
			"fr": {"Du nouveau sur vos services chez {nom}", "Bonjour,\n\n{nouveautes}\n\nLe détail : {lien}\n\nPour ne plus recevoir ces messages : {compte}\n"},
			"en": {"News about your services at {nom}", "Hello,\n\n{nouveautes}\n\nDetails: {lien}\n\nTo stop receiving these messages: {compte}\n"},
		}},
	{LetterSignIn, "Connexion depuis un nouvel appareil", []LetterVar{varName,
		{Word: "appareil", Help: "Le navigateur et le système, tels qu'ils se présentent", Needed: true, Example: "Firefox, Windows"},
		{Word: "ip", Help: "L'adresse IP", Example: "203.0.113.10"},
		{Word: "date", Help: "Le jour et l'heure", Example: "31/12/2026 19:30 CET"},
		{Word: "lien", Help: "La page Sécurité", Needed: true, Example: "https://clients.example.com/securite"}},
		map[string]Letter{
			"fr": {"Nouvelle connexion à {nom}", "Bonjour,\n\nVotre accès à {nom} a été ouvert depuis un nouvel appareil.\n\nAppareil : {appareil}\nAdresse IP : {ip}\nDate : {date}\n\nSi c'était vous, il n'y a rien à faire. Sinon, fermez cette session et changez votre mot de passe :\n\n{lien}\n"},
			"en": {"New sign-in to {nom}", "Hello,\n\nYour access to {nom} was opened from a new device.\n\nDevice: {appareil}\nIP address: {ip}\nDate: {date}\n\nIf it was you, there is nothing to do. Otherwise, close this session and change your password:\n\n{lien}\n"},
		}},
}

// LetterOf finds a kind of letter.
func LetterOf(id string) (LetterKind, bool) {
	i := slices.IndexFunc(Letters, func(k LetterKind) bool { return k.ID == id })
	if i < 0 {
		return LetterKind{}, false
	}
	return Letters[i], true
}

// Own is Cairn's own text.
func (k LetterKind) Own(lang string) Letter { return k.texts[letterLang(lang)] }

func letterLang(lang string) string {
	if lang == "en" {
		return lang
	}
	return "fr"
}

// CustomLetter replaces the text of a letter in one language.
type CustomLetter struct {
	Kind    string `bson:"kind" json:"kind"`
	Lang    string `bson:"lang" json:"lang"`
	Subject string `bson:"subject" json:"subject"`
	Text    string `bson:"text" json:"text"`
}

const (
	maxLetterSubject = 150
	maxLetterText    = 5000
)

var letterMark = regexp.MustCompile(`\{[^{}\s]*\}`)

// Check cleans and checks a text, so that a mistake shows when it is written
// and not in the mailbox of a customer.
func (c *CustomLetter) Check() error {
	k, ok := LetterOf(c.Kind)
	if !ok || !slices.Contains(LetterLangs, c.Lang) {
		return errors.New("Modèle d'e-mail inconnu")
	}
	c.Subject = strings.TrimSpace(c.Subject)
	c.Text = strings.TrimSpace(strings.ReplaceAll(c.Text, "\r\n", "\n")) + "\n"
	odd := func(r rune) bool { return !unicode.IsPrint(r) }
	if c.Subject == "" || utf8.RuneCountInString(c.Subject) > maxLetterSubject || strings.ContainsFunc(c.Subject, odd) {
		return errors.New("Objet : une seule ligne, 150 caractères au plus")
	}
	if utf8.RuneCountInString(c.Text) > maxLetterText || strings.ContainsFunc(c.Text, func(r rune) bool { return r != '\n' && r != '\t' && odd(r) }) {
		return errors.New("Message : 5000 caractères au plus, sans caractère spécial invisible")
	}
	for _, mark := range letterMark.FindAllString(c.Subject+c.Text, -1) {
		if !slices.ContainsFunc(k.Vars, func(v LetterVar) bool { return v.Mark() == mark }) {
			return fmt.Errorf("Mot inconnu : %s", mark)
		}
	}
	for _, v := range k.Vars {
		if v.Needed && !strings.Contains(c.Text, v.Mark()) {
			return fmt.Errorf("Il manque dans le message : %s", v.Mark())
		}
		if v.Word != varName.Word && strings.Contains(c.Subject, v.Mark()) {
			return errors.New("Dans l'objet, seul {nom} peut être utilisé")
		}
	}
	return nil
}

// CleanLetters checks a list, one text for each kind and language.
func CleanLetters(list []CustomLetter) ([]CustomLetter, error) {
	out := slices.Clone(list)
	for i := range out {
		if err := out[i].Check(); err != nil {
			return nil, err
		}
		if slices.ContainsFunc(out[:i], out[i].same) {
			return nil, fmt.Errorf("Modèle d'e-mail donné deux fois : %s, %s", out[i].Kind, out[i].Lang)
		}
	}
	return out, nil
}

func (c CustomLetter) same(o CustomLetter) bool { return c.Kind == o.Kind && c.Lang == o.Lang }

// LetterText is the text in force, before its words are replaced. own tells
// that it is the one of the hoster.
func (s Settings) LetterText(kind, lang string) (l Letter, own bool) {
	k, _ := LetterOf(kind)
	c := CustomLetter{Kind: kind, Lang: letterLang(lang)}
	if i := slices.IndexFunc(s.Letters, c.same); i >= 0 {
		return Letter{s.Letters[i].Subject, s.Letters[i].Text}, true
	}
	return k.Own(lang), false
}

// WithLetter sets or, with a nil text, removes one.
func (s Settings) WithLetter(kind, lang string, text *Letter) Settings {
	c := CustomLetter{Kind: kind, Lang: lang}
	s.Letters = slices.DeleteFunc(slices.Clone(s.Letters), c.same)
	if text != nil {
		c.Subject, c.Text = text.Subject, text.Text
		s.Letters = append(s.Letters, c)
	}
	return s
}

// Letter writes a letter. values are by word, news by line. They are replaced
// once, so a value that looks like a {word} stays what it is.
func (s Settings) Letter(kind, lang, name string, values map[string]string, news ...string) Letter {
	text, _ := s.LetterText(kind, lang)
	pairs := []string{varName.Mark(), oneLine(name)}
	for word, v := range values {
		pairs = append(pairs, "{"+word+"}", oneLine(v))
	}
	if kind == LetterNews {
		var lines []string
		for _, l := range news {
			lines = append(lines, "- "+oneLine(l))
		}
		pairs = append(pairs, "{nouveautes}", strings.Join(lines, "\n"))
	}
	r := strings.NewReplacer(pairs...)
	return Letter{oneLine(r.Replace(text.Subject)), r.Replace(text.Text)}
}

// Example shows a text as a customer would get it.
func (k LetterKind) Example(l Letter, name string) Letter {
	pairs := []string{varName.Mark(), oneLine(name)}
	for _, v := range k.Vars[1:] {
		pairs = append(pairs, v.Mark(), v.Example)
	}
	r := strings.NewReplacer(pairs...)
	return Letter{r.Replace(l.Subject), r.Replace(l.Text)}
}

// oneLine: a name must not draw lines of its own in a letter.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
