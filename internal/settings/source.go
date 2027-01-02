package settings

import (
	"cmp"
	"context"
	"encoding/pem"
	"net"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/gear"
	"github.com/kenyrb974/cairn/internal/httpx"
	"github.com/kenyrb974/cairn/internal/store"
)

// CloudflareAPI is the only address of a cloudflare source set here.
const CloudflareAPI = "https://api.cloudflare.com/client/v4"

// SourceTypes can be set in the console. A "dir" source only among the
// folders of CAIRN_BACKUP_DIRS: an account of the console must not list any
// folder of the machine.
var SourceTypes = []string{"clientxcms", "whmcs", "paymenter", "fossbilling", "pterodactyl", "pelican", "pufferpanel", "proxmox", "cloudflare", "ovh", "powerdns", "discord", "loki", "prometheus", "redfish", "ipmi", "snmp",
	"pterodactyl-backups", "pelican-backups", "pufferpanel-backups", "proxmox-backups", "pbs", "s3", "gdrive", "dir"}

// fixedURL: these services have one address, the form does not ask for it.
var fixedURL = map[string]string{"cloudflare": CloudflareAPI, "gdrive": config.GoogleAPI, "discord": config.DiscordAPI}

func FixedURL(typ string) bool { return fixedURL[typ] != "" }

// PrepareSource checks a form and returns the source ready to be tested
// or saved. in.Token and in.Identifier are what was typed; empty keeps
// what is stored. So does in.ClientToken, which is optional.
func (m *Manager) PrepareSource(ctx context.Context, in config.Source, isNew bool) (config.Source, error) {
	var none config.Source
	st := m.State()
	old, exists := st.Source(in.Name) // a name from cairn.json may hold capitals
	if isNew {
		in.Name = strings.ToLower(strings.TrimSpace(in.Name))
		exists = slices.ContainsFunc(st.Sources, func(s Source) bool { return strings.EqualFold(s.Name, in.Name) })
		if !nameRe.MatchString(in.Name) {
			return none, ErrName
		}
		if in.Name == core.ManualSource {
			return none, ErrExists
		}
		if exists {
			return none, ErrExists
		}
		if ns, ok := m.Store.(store.NetworkStore); ok {
			linked, err := ns.CloudflareAccounts(ctx)
			if err != nil {
				return none, err
			}
			if slices.ContainsFunc(linked, func(a store.CloudflareAccount) bool { return a.Name == in.Name }) {
				return none, ErrExists
			}
		}
	} else {
		if !exists {
			return none, ErrUnknown
		}
		in.Type = old.Type
	}
	if !slices.Contains(SourceTypes, in.Type) {
		return none, ErrType
	}

	if in.Type == "dir" && (exists && old.Origin == File || !slices.Contains(m.File.BackupDirs, in.Path)) {
		return none, ErrDir
	}
	if in.Type != "dir" {
		in.Path = ""
	}

	in.URL = strings.TrimSpace(in.URL)
	if fixed := fixedURL[in.Type]; fixed != "" {
		in.URL = fixed
		if exists {
			in.URL = old.URL // another address can only come from cairn.json
		}
	}
	if in.Type == "dir" || in.HasDevices() {
		in.URL = ""
	} else if err := checkAddress(in.URL); err != nil {
		return none, err
	}

	in.CAFile, in.CAPEM = "", strings.TrimSpace(in.CAPEM)
	if in.CAPEM != "" {
		if b, _ := pem.Decode([]byte(in.CAPEM)); !httpx.IsPEM(in.CAPEM) || b == nil || b.Type != "CERTIFICATE" {
			return none, ErrCA
		}
	}
	if in.Link != "" {
		if _, ok := st.Source(in.Link); !ok || in.Link == in.Name {
			return none, ErrLink
		}
	}
	if in.MaxAgeRaw = strings.TrimSpace(in.MaxAgeRaw); in.MaxAgeRaw != "" {
		if d, err := config.ParseAge(in.MaxAgeRaw); err != nil || d < time.Hour {
			return none, ErrMaxAge
		}
	}
	if in.Type == "dir" { // nothing to sign in to
		in.Token, in.Identifier, in.ClientToken, in.CAPEM = "", "", "", ""
		return in, in.Resolve(secrets{}.get)
	}
	switch {
	case in.Type == "s3" && in.Bucket == "":
		return none, ErrBucket
	case in.Type == "gdrive" && in.Folder == "":
		return none, ErrFolder
	case in.Type == "discord" && !in.DiscordIDs():
		return none, ErrDiscord
	}

	in.Token, in.Identifier = strings.TrimSpace(in.Token), strings.TrimSpace(in.Identifier)
	in.ClientToken = strings.TrimSpace(in.ClientToken)
	if in.HasDevices() {
		if err := keepDevices(&in, old, exists); err != nil {
			return none, err
		}
		sec := sourceSecrets(in)
		nameSecrets(&in, sec)
		return in, in.Resolve(sec.get)
	}
	in.Hosts = nil
	if in.OptionalSignIn() {
		if err := keepOptional(&in, old, exists); err != nil {
			return none, err
		}
		sec := sourceSecrets(in)
		nameSecrets(&in, sec)
		return in, in.Resolve(sec.get)
	}
	if !in.TakesClientToken() {
		in.ClientToken = ""
	}
	keep := in.Token == "" || in.NeedsIdentifier() && in.Identifier == "" || in.ClientToken == "" && (old.ClientToken != "" || in.NeedsClientToken())
	if keep {
		if !exists || old.Token == "" {
			return none, ErrSecret
		}
		if !sameTarget(old.URL, in.URL) {
			return none, ErrSecretAgain
		}
		if in.Token == "" {
			in.Token = old.Token
		}
		if in.Identifier == "" {
			in.Identifier = old.Identifier
		}
		if in.ClientToken == "" {
			in.ClientToken = old.ClientToken
		}
	}
	if in.Type == "gdrive" {
		if !strings.HasPrefix(in.Token, "{") && !(exists && in.Token == old.Token) {
			return none, ErrGoogleKey
		}
	} else if !printable(in.Token) || !printable(in.Identifier) || !printable(in.ClientToken) {
		return none, ErrSecretChars
	}
	if in.NeedsIdentifier() && in.Identifier == "" || in.NeedsClientToken() && in.ClientToken == "" {
		return none, ErrSecret
	}
	switch in.Type {
	case "proxmox", "proxmox-backups":
		if !strings.Contains(in.Token, "!") || !strings.Contains(in.Token, "=") {
			return none, ErrPVEToken
		}
	case "pbs":
		if !strings.Contains(in.Token, "!") || !strings.Contains(in.Token, ":") {
			return none, ErrPBSToken
		}
	}
	sec := sourceSecrets(in)
	nameSecrets(&in, sec)
	if err := in.Resolve(sec.get); err != nil {
		return none, err
	}
	return in, nil
}

// keepOptional completes the form of a source whose sign-in is optional, with
// what is stored. A stored secret only goes to the address it was typed for.
func keepOptional(in *config.Source, old Source, exists bool) error {
	in.Tenant, in.HostLabel, in.ServiceLabel = strings.TrimSpace(in.Tenant), strings.TrimSpace(in.HostLabel), strings.TrimSpace(in.ServiceLabel)
	if !printable(in.Token) || !printable(in.Identifier) {
		return ErrSecretChars
	}
	if exists && old.Token != "" && in.Token == "" {
		if !sameTarget(old.URL, in.URL) {
			return ErrSecretAgain
		}
		in.Token = old.Token
	}
	if exists && in.Identifier == "" && sameTarget(old.URL, in.URL) {
		in.Identifier = old.Identifier
	}
	if in.Identifier != "" && in.Token == "" {
		return ErrSecret
	}
	if in.CheckLabels() != nil {
		return ErrLabel
	}
	return nil
}

// keepDevices completes the form of a list of devices with what is stored. A
// stored secret never goes to a device it was not typed for: a new line asks
// for it again.
func keepDevices(in *config.Source, old Source, exists bool) error {
	list, err := gear.Parse(in.HostList())
	if err != nil {
		return ErrDevices
	}
	if !printable(in.Token) || !printable(in.Identifier) || !printable(in.ClientToken) {
		return ErrSecretChars
	}
	if exists && (in.Token == "" || in.Identifier == "" || in.ClientToken == "") {
		if known, err := gear.Parse(old.HostList()); in.Token == "" && (err != nil || slices.ContainsFunc(list, func(d gear.Device) bool {
			return !slices.ContainsFunc(known, func(k gear.Device) bool { return k.Host == d.Host && k.Pin == d.Pin })
		})) {
			return ErrSecretAgain
		}
		in.Identifier = cmp.Or(in.Identifier, old.Identifier)
		if in.Token == "" { // a new one may come without the other
			in.Token, in.ClientToken = old.Token, cmp.Or(in.ClientToken, old.ClientToken)
		}
	}
	if in.Type != "snmp" || in.Identifier == "" {
		in.ClientToken = ""
	}
	if in.Token == "" || in.NeedsIdentifier() && in.Identifier == "" {
		return ErrSecret
	}
	if in.Type == "snmp" && in.Identifier != "" && (len(in.Token) < 8 || in.ClientToken != "" && len(in.ClientToken) < 8) {
		return ErrSNMPShort
	}
	return nil
}

// SaveSource stores a source returned by PrepareSource.
func (m *Manager) SaveSource(ctx context.Context, src config.Source, version int, by string) error {
	return m.save(ctx, SourceKey(src.Name), storedSource(src), sourceSecrets(src), version, by)
}

// nameSecrets makes Resolve read the secrets of a setting.
func nameSecrets(s *config.Source, sec secrets) {
	s.TokenEnv, s.IdentifierEnv, s.ClientTokenEnv = "token", "identifier", ""
	if s.OptionalSignIn() || s.Type == "snmp" { // each is optional
		if sec["token"] == "" {
			s.TokenEnv = ""
		}
		if sec["identifier"] == "" {
			s.IdentifierEnv = ""
		}
	}
	if sec["client_token"] != "" {
		s.ClientTokenEnv = "client_token"
	}
}

// storedSource drops what only makes sense in cairn.json.
func storedSource(s config.Source) config.Source {
	s.TokenEnv, s.IdentifierEnv, s.ClientTokenEnv, s.CAFile = "", "", "", ""
	return s
}

func sourceSecrets(s config.Source) secrets {
	if s.Type == "dir" {
		return nil
	}
	if s.Token == "" { // without sign-in
		return nil
	}
	out := secrets{"token": s.Token}
	if s.Identifier != "" {
		out["identifier"] = s.Identifier
	}
	if s.ClientToken != "" {
		out["client_token"] = s.ClientToken
	}
	return out
}

// caText returns the certificate of a source, read from its file when it
// comes from cairn.json.
func caText(s config.Source) (string, error) {
	if s.CAPEM != "" || s.CAFile == "" {
		return s.CAPEM, nil
	}
	raw, err := os.ReadFile(s.CAFile)
	return string(raw), err
}

// CAText is shown in the form: a certificate is not a secret.
func (s Source) CAText() string {
	t, _ := caText(s.Source)
	return t
}

func checkAddress(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.ContainsAny(raw, " \\") {
		return ErrAddress
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if h := u.Hostname(); h == "localhost" || h == "127.0.0.1" || h == "::1" {
			return nil
		}
		return ErrHTTPS
	}
	return ErrAddress
}

// sameTarget: both addresses lead to the same server and port.
func sameTarget(a, b string) bool { return target(a) != "" && target(a) == target(b) }

func target(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return ""
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"https": "443", "http": "80"}[u.Scheme]
	}
	return u.Scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

func printable(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' })
}
