// Package mask hides secrets and personal data in a text such as a log.
// Secrets hides only the secrets, for a page read by the team; a Mask hides
// personal data as well, before a text leaves Cairn.
//
// It recognises shapes, field names and the names it is given. It cannot
// recognise everything: never present its result as free of secrets.
package mask

import (
	"cmp"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Kinds of masked values. They are also the words of the placeholders, so
// that the model still understands what stood there: "[ip-2]".
const (
	KindSecret    = "secret"
	KindCustomer  = "client"
	KindServer    = "serveur"
	KindMachine   = "machine"
	KindDomain    = "domaine"
	KindEmail     = "email"
	KindIP        = "ip"
	KindPrivateIP = "ip-privee"
	KindMAC       = "mac"
	KindID        = "id"
	KindUser      = "utilisateur"
	KindPlayer    = "joueur"
	KindPhone     = "telephone"
	KindBank      = "compte-bancaire"
	KindExtra     = "masque"
	KindChat      = "message"
)

const (
	secretMark = "[secret]"
	chatMark   = "[message]"
)

// Known is a name of the inventory: it is masked wherever it stands.
type Known struct{ Kind, Value string }

// Mask replaces secrets and personal data before a text leaves Cairn. The
// same value always gets the same placeholder, in every text of a request.
// Restore puts the values back in the answer, except the secrets.
//
// It recognises shapes and known names: it cannot recognise everything,
// which is why the person reads the result before it is sent.
type Mask struct {
	known []Known
	marks map[string]string // kind and lower-case value -> placeholder
	back  map[string]string // placeholder -> value
	next  map[string]int
	count map[string]int
}

func New(known []Known) *Mask {
	m := &Mask{marks: map[string]string{}, back: map[string]string{}, next: map[string]int{}, count: map[string]int{}}
	m.Add(known...)
	return m
}

// Words too common to be masked, even when a customer or a server is
// called that.
var common = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`server serveur client customer service minecraft spigot paper java node panel admin root main test tests web www mail
		database mysql mariadb mongodb redis docker nginx apache system host local localhost container error erreur info warn warning debug fatal thread
		player joueur user users connection unknown null none true false game discord proxmox pterodactyl pelican wings cloudflare cairn world console plugin default`) {
		common[w] = true
	}
}

// Add declares more names to mask.
func (m *Mask) Add(known ...Known) {
	for _, k := range known {
		k.Value = strings.TrimSpace(k.Value)
		if utf8.RuneCountInString(k.Value) < 3 || k.Kind != KindExtra && common[strings.ToLower(k.Value)] {
			continue
		}
		m.known = append(m.known, k)
	}
	// Longest first: "alice.example.net" before "alice".
	slices.SortStableFunc(m.known, func(a, b Known) int { return cmp.Compare(len(b.Value), len(a.Value)) })
}

func (m *Mask) mark(kind, value string) string {
	m.count[kind]++
	switch kind {
	case KindSecret:
		return secretMark
	case KindChat:
		return chatMark
	}
	key := kind + "\x00" + strings.ToLower(value)
	if p, ok := m.marks[key]; ok {
		return p
	}
	m.next[kind]++
	p := fmt.Sprintf("[%s-%d]", kind, m.next[kind])
	// A value may hold a mark written earlier: "/home/alice-[ip-1]".
	m.marks[key], m.back[p] = p, m.Restore(value)
	return p
}

// Count is how many values of a kind were masked.
type Count struct {
	Kind string
	N    int
}

func (m *Mask) Counts() []Count {
	var out []Count
	for k, n := range m.count {
		out = append(out, Count{k, n})
	}
	slices.SortFunc(out, func(a, b Count) int { return cmp.Or(cmp.Compare(b.N, a.N), strings.Compare(a.Kind, b.Kind)) })
	return out
}

var markRe = regexp.MustCompile(`\[[a-z-]+-\d+\]`)

// Restore puts the real values back, for the person who asked.
func (m *Mask) Restore(s string) string {
	return markRe.ReplaceAllStringFunc(s, func(p string) string {
		if v, ok := m.back[p]; ok {
			return v
		}
		return p
	})
}

// --- secrets -----------------------------------------------------------------

const (
	secretWord = `(?:password|passwd|passphrase|pwd|secret|token|api[_.-]?key|access[_.-]?key|private[_.-]?key|encryption[_.-]?key|app[_.-]?key|credentials?|mot[ _]de[ _]passe|mdp)`
	// A name that holds such a word (DB_PASSWORD, "client_secret") or ends
	// with "pass" (db_pass).
	secretName = `(?:[\w.-]*` + secretWord + `[\w.-]*|(?:[\w.-]*[_.-])?pass|(?:[\w.-]*[_.-])?pin)`
)

var (
	pemRe = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY[A-Z0-9 ]*-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY[A-Z0-9 ]*-----|\z)`)
	// The whole rest of the line is the secret.
	headerRe = regexp.MustCompile(`(?i)((?:proxy-)?authorization|(?:set-)?cookie|x-[\w-]*(?:token|key|secret|auth)[\w-]*)(\\*["']?\s*[:=]\s*)[^\n]+`)
	lineRe   = regexp.MustCompile(`(?im)^(\s*(?:export\s+|set\s+|-\s+)?["']?` + secretName + `["']?\s*[:=]\s*)([^\n]+)$`)
	pairRe   = regexp.MustCompile(`(?i)(\b` + secretName + `\\*["']?\]?\s*(?:=>|:=|[:=])\s*)(\\"[^\n]*?\\"|"(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'|[^\s,;&"'}\])]+)`)
	// A list, on one line or several.
	listRe   = regexp.MustCompile(`(?i)(\b` + secretName + `\\*["']?\]?\s*(?:=>|:=|[:=])\s*)(\[[^\[\]]*\])`)
	flagRe   = regexp.MustCompile(`(?i)(\s--?` + secretName + `[ =]+)("[^"\n]*"|'[^'\n]*'|\S+)`)
	mysqlRe  = regexp.MustCompile(`(?i)(\b(?:mysql|mariadb)\w*\b[^\n]*?\s-p)([^\s-]\S*)`)
	curlRe   = regexp.MustCompile(`(\s(?:-u|--user)[ =]+)["']?[^\s:"']+:[^\s"']+["']?`)
	urlRe    = regexp.MustCompile(`(\b[a-zA-Z][a-zA-Z0-9+.-]*://)(?:[^\s:/@"']*:[^\s"']*|[^\s/@"']+)@`)
	xmlRe    = regexp.MustCompile(`(?i)(<(?:[\w-]+:)?` + secretName + `(?:\s[^<>]*)?>\s*)([^<\n]+)`)
	queryRe  = regexp.MustCompile(`(?i)([?&](?:code|key|sig|signature|x-amz-(?:signature|credential|security-token))=)([^\s&"'#]+)`)
	bearerRe = regexp.MustCompile(`(?i)\b(bearer|basic)(\s+)[A-Za-z0-9._~+/=-]{16,}`)
	// Shapes that well-known tools give to their secrets.
	shapeRe = regexp.MustCompile(`https?://(?:\w+\.)?discord(?:app)?\.com/api/webhooks/\S+|https://hooks\.slack\.com/\S+` +
		`|\bbot\d{6,12}:[\w-]{30,}|\b\d{6,12}:[\w-]{30,}` +
		`|\beyJ[\w-]{6,}\.[\w-]{6,}(?:\.[\w-]*)?` +
		`|\b(?:ptl[ac]_|papp_|pacc_|sk-|sk_live_|sk_test_|rk_live_|whsec_|gh[pousr]_|github_pat_|glpat-|xox[abprs]-|AKIA|ASIA|AIza|hf_|npm_|dop_v1_|cairn_)[\w-]{10,}` +
		`|\bssh-(?:rsa|ed25519|dss)\s+[A-Za-z0-9+/=]{20,}|\$2[aby]\$\d\d\$[./A-Za-z0-9]{40,}`)
	longRe = regexp.MustCompile(`[A-Za-z0-9_\-+/=]{24,}`)
)

// Values that explain a failure and are nobody's secret: "using password: YES".
var plainValues = map[string]bool{"yes": true, "no": true, "null": true, "nil": true, "none": true, "true": true, "false": true, "expired": true,
	"invalid": true, "missing": true, "empty": true, "required": true, "incorrect": true, "wrong": true, "not": true, "is": true, "undefined": true}

func plain(v string) bool {
	v = strings.Trim(strings.TrimSpace(v), `"'\.,;()`)
	return v == "" || plainValues[strings.ToLower(v)] || v == "[]" || v == "[" || anyMarkRe.MatchString(v+"]")
}

func (m *Mask) secrets(s string) string {
	sub := func(re *regexp.Regexp, fn func(g []string) string) {
		s = re.ReplaceAllStringFunc(s, func(all string) string { return fn(re.FindStringSubmatch(all)) })
	}
	secret := func() string { return m.mark(KindSecret, "") }
	keepName := func(g []string) string {
		if plain(g[2]) {
			return g[0]
		}
		return g[1] + secret()
	}
	sub(pemRe, func([]string) string { return secret() })
	sub(shapeRe, func([]string) string { return secret() })
	sub(headerRe, func(g []string) string { return g[1] + g[2] + secret() })
	sub(urlRe, func(g []string) string { return g[1] + secret() + "@" })
	sub(bearerRe, func(g []string) string { return g[1] + g[2] + secret() })
	sub(listRe, keepName)
	sub(lineRe, keepName)
	sub(pairRe, keepName)
	sub(flagRe, keepName)
	sub(mysqlRe, keepName)
	sub(xmlRe, keepName)
	sub(queryRe, keepName)
	sub(curlRe, func(g []string) string { return g[1] + secret() })
	return s
}

// randomLooking tells a key from a long name: it mixes letters and digits
// and has a long part without separator.
func randomLooking(s string) bool {
	letters, digits, part, longest := 0, 0, 0, 0
	for _, r := range s {
		switch {
		case r == '-' || r == '_' || r == '/':
			part = 0
			continue
		case r >= '0' && r <= '9':
			digits++
		case unicode.IsLetter(r):
			letters++
		}
		part++
		longest = max(longest, part)
	}
	return letters >= 2 && digits >= 2 && longest >= 16
}

// --- personal data -------------------------------------------------------------

var (
	emailRe = regexp.MustCompile(`[\p{L}0-9._%+-]+@[\p{L}0-9-]+(?:\.[\p{L}0-9-]+)+`)
	ipv4Re  = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	ipv6Re  = regexp.MustCompile(`[0-9A-Fa-f]*:[0-9A-Fa-f:]*:[0-9A-Fa-f:]*(?:\d{1,3}(?:\.\d{1,3}){3})?`)
	macRe   = regexp.MustCompile(`\b(?:[0-9A-Fa-f]{2}[:-]){5}[0-9A-Fa-f]{2}\b`)
	uuidRe  = regexp.MustCompile(`\b[0-9a-fA-F]{8}-(?:[0-9a-fA-F]{4}-){3}[0-9a-fA-F]{12}\b`)
	hostRe  = regexp.MustCompile(`\b(?:[A-Za-z0-9_](?:[A-Za-z0-9_-]*[A-Za-z0-9])?\.)+[A-Za-z][A-Za-z0-9-]*\b`)
	homeRe  = regexp.MustCompile(`(/home/|/Users/|[A-Za-z]:\\+Users\\+)([^\s/\\:"']+)`)
	ibanRe  = regexp.MustCompile(`\b[A-Z]{2}\d{2}(?: ?[A-Z0-9]{4}){3,7}(?: ?[A-Z0-9]{1,3})?\b`)
	cardRe  = regexp.MustCompile(`\b\d(?:[ -]?\d){12,18}\b`)
	phoneRe = regexp.MustCompile(`(?:\+\d{1,3}[ .-]?(?:\(0\)[ .-]?)?\d(?:[ .-]?\d){7,11}|\b0[1-9](?:[ .-]\d{2}){4}|\b0[67]\d{8})\b`)

	chatRe    = regexp.MustCompile(`(?m)(\]:?\s*(?:\[[^\]\n]*\]\s*)*<)(\w{3,16})(>\s+)([^\n]+)$`)
	playerRes = []*regexp.Regexp{
		regexp.MustCompile(`UUID of player (\w{3,16}) is`),
		regexp.MustCompile(`\b(\w{3,16})\[/[0-9a-fA-F.:\[]`),
		regexp.MustCompile(`\b(\w{3,16}) (?:joined|left) the game`),
		regexp.MustCompile(`\b(\w{3,16}) lost connection`),
		regexp.MustCompile(`\b(\w{3,16}) issued server command`),
	}
)

// Endings that make a dotted word a host name rather than a file or a
// class ("server.properties", "java.lang.String").
var hostEndings = map[string]bool{}

// Hosts everybody uses: knowing which one failed explains the failure.
var publicHosts = strings.Fields(`docker.io docker.com ghcr.io quay.io github.com githubusercontent.com gitlab.com letsencrypt.org mojang.com minecraft.net
	minecraftservices.com papermc.io spigotmc.org curseforge.com modrinth.com maven.org npmjs.org pypi.org debian.org ubuntu.com cloudflare.com
	discord.com discord.gg google.com googleapis.com steampowered.com steamcontent.com java.net proxmox.com pterodactyl.io pelican.dev`)

func init() {
	for _, w := range strings.Fields(`com net org fr eu be ch de uk es it nl lu pt pl ca us io me gg dev app cloud host hosting site online store shop tech
		info biz name pro xyz fun games game live tv co ovh re nc pf gp mq gf yt mc at cz dk fi gr hu ie no ro ru se tr ua br in jp cn au nz ma tn dz sn ci cm
		space website digital agency club link one top wiki world zone network systems services solutions page blog art email social arpa lan local internal home`) {
		hostEndings[w] = true
	}
}

func hostname(s string) bool {
	low := strings.ToLower(s)
	if !hostEndings[low[strings.LastIndexByte(low, '.')+1:]] {
		return false
	}
	return !slices.ContainsFunc(publicHosts, func(p string) bool { return low == p || strings.HasSuffix(low, "."+p) })
}

var systemHomes = map[string]bool{"container": true, "runner": true, "public": true, "default": true, "ubuntu": true, "debian": true}

func (m *Mask) address(s string) string {
	a, err := netip.ParseAddr(s)
	if err != nil || a.IsLoopback() || a.IsUnspecified() || a == netip.AddrFrom4([4]byte{255, 255, 255, 255}) {
		return s
	}
	if a.Unmap().IsPrivate() || a.IsLinkLocalUnicast() {
		return m.mark(KindPrivateIP, s)
	}
	return m.mark(KindIP, s)
}

// Learn returns the names of players found in a text, to mask them
// everywhere. Game servers write them next to an address or in a known
// sentence.
func Learn(s string) []Known {
	var out []Known
	found := func(list [][]string, i int) {
		for _, g := range list {
			if k := (Known{KindPlayer, g[i]}); !slices.Contains(out, k) && len(out) < 500 {
				out = append(out, k)
			}
		}
	}
	for _, re := range playerRes {
		found(re.FindAllStringSubmatch(s, -1), 1)
	}
	found(chatRe.FindAllStringSubmatch(s, -1), 2)
	return out
}

// names masks the known names, whole words only, whatever their case.
func (m *Mask) names(s string) string {
	low := strings.ToLower(s)
	for _, k := range m.known {
		if !strings.Contains(low, strings.ToLower(k.Value)) {
			continue
		}
		re := regexp.MustCompile(`(?i)` + regexp.QuoteMeta(k.Value))
		var b strings.Builder
		last := 0
		for _, loc := range re.FindAllStringIndex(s, -1) {
			before, _ := utf8.DecodeLastRuneInString(s[:loc[0]])
			after, _ := utf8.DecodeRuneInString(s[loc[1]:])
			if wordRune(before) || wordRune(after) || inMark(s, loc[0]) {
				continue
			}
			b.WriteString(s[last:loc[0]])
			b.WriteString(m.mark(k.Kind, s[loc[0]:loc[1]]))
			last = loc[1]
		}
		if last > 0 {
			b.WriteString(s[last:])
			s = b.String()
			low = strings.ToLower(s)
		}
	}
	return s
}

func wordRune(r rune) bool { return r != utf8.RuneError && (unicode.IsLetter(r) || unicode.IsDigit(r)) }

// inMark: position i is inside a placeholder already written.
func inMark(s string, i int) bool {
	open := strings.LastIndexByte(s[max(0, i-24):i], '[')
	if open < 0 {
		return false
	}
	open += max(0, i-24)
	loc := anyMarkRe.FindStringIndex(s[open:])
	return loc != nil && open+loc[1] > i
}

var anyMarkRe = regexp.MustCompile(`^\[(?:[a-z-]+-\d+|secret|message)\]`)

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|§[0-9a-fk-orA-FK-OR]`)

// Clean drops colours and invisible characters, which could also hide a
// secret from the patterns.
func Clean(s string) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "?"), "\r\n", "\n")
	s = ansiRe.ReplaceAllString(s, "")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r == '\r':
			return '\n'
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return -1
		}
		return r
	}, s)
}

// Text masks one text.
func (m *Mask) Text(s string) string {
	s = m.secrets(Clean(s))
	s = chatRe.ReplaceAllStringFunc(s, func(all string) string {
		g := chatRe.FindStringSubmatch(all)
		return g[1] + g[2] + g[3] + m.mark(KindChat, "")
	})
	simple := func(re *regexp.Regexp, kind string) {
		s = re.ReplaceAllStringFunc(s, func(v string) string { return m.mark(kind, v) })
	}
	simple(emailRe, KindEmail)
	s = m.names(s)
	simple(uuidRe, KindID)
	simple(macRe, KindMAC)
	s = ipv4Re.ReplaceAllStringFunc(s, m.address)
	s = m.ipv6s(s)
	s = hostRe.ReplaceAllStringFunc(s, func(v string) string {
		if hostname(v) {
			return m.mark(KindDomain, v)
		}
		return v
	})
	s = homeRe.ReplaceAllStringFunc(s, func(all string) string {
		g := homeRe.FindStringSubmatch(all)
		if systemHomes[strings.ToLower(g[2])] || strings.HasPrefix(g[2], "[") {
			return all
		}
		return g[1] + m.mark(KindUser, g[2])
	})
	s = ibanRe.ReplaceAllStringFunc(s, func(v string) string {
		if iban(v) {
			return m.mark(KindBank, v)
		}
		return v
	})
	s = cardRe.ReplaceAllStringFunc(s, func(v string) string {
		if luhn(v) {
			return m.mark(KindBank, v)
		}
		return v
	})
	simple(phoneRe, KindPhone)
	return m.random(s)
}

// random hides what looks like a key without a name next to it. It comes
// last: identifiers and hosts have marks of their own.
func (m *Mask) random(s string) string {
	return longRe.ReplaceAllStringFunc(s, func(v string) string {
		if randomLooking(v) && !uuidRe.MatchString(v) {
			return m.mark(KindSecret, "")
		}
		return v
	})
}

// Secrets hides the secrets of a line or of a whole text, and nothing else:
// addresses, e-mails and names stay. n is how many were hidden. Colours and
// invisible characters are removed.
//
// Line by line, a private key written over several lines is only recognised
// by the look of each line: give the lines together when they are at hand.
func Secrets(s string) (out string, n int) {
	m := New(nil)
	out = m.random(m.secrets(Clean(s)))
	return out, m.count[KindSecret]
}

// ipv6s masks the IPv6 addresses, but not "std::vector".
func (m *Mask) ipv6s(s string) string {
	var b strings.Builder
	last := 0
	for _, loc := range ipv6Re.FindAllStringIndex(s, -1) {
		before, _ := utf8.DecodeLastRuneInString(s[:loc[0]])
		after, _ := utf8.DecodeRuneInString(s[loc[1]:])
		if wordRune(before) || wordRune(after) {
			continue
		}
		b.WriteString(s[last:loc[0]])
		b.WriteString(m.ipv6(s[loc[0]:loc[1]]))
		last = loc[1]
	}
	return b.String() + s[last:]
}

// ipv6 masks an address, also when a port or a colon follows it.
func (m *Mask) ipv6(v string) string {
	for end := len(v); end > 2; {
		if _, err := netip.ParseAddr(v[:end]); err == nil {
			return m.address(v[:end]) + v[end:]
		}
		if end = strings.LastIndexByte(v[:end], ':'); end < 0 {
			break
		}
	}
	return v
}

func luhn(s string) bool {
	sum, n := 0, 0
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] < '0' || s[i] > '9' {
			continue
		}
		d := int(s[i] - '0')
		if n%2 == 1 {
			if d *= 2; d > 9 {
				d -= 9
			}
		}
		sum += d
		n++
	}
	return sum%10 == 0
}

func iban(s string) bool {
	s = strings.ReplaceAll(s, " ", "")
	rem := 0
	for _, r := range s[4:] + s[:4] {
		if r >= 'A' {
			rem = (rem*100 + int(r-'A') + 10) % 97
		} else {
			rem = (rem*10 + int(r-'0')) % 97
		}
	}
	return rem == 1
}
