package extension

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Check normalises a value typed for this setting.
func (f ConfigField) Check(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		if f.Required {
			return "", fmt.Errorf("%s : à remplir", f.Label)
		}
		return "", nil
	}
	if len(v) > 4096 || !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
		return "", fmt.Errorf("%s : valeur trop longue ou illisible", f.Label)
	}
	switch f.Type {
	case "number":
		if _, err := strconv.ParseFloat(v, 64); err != nil {
			return "", fmt.Errorf("%s : nombre attendu", f.Label)
		}
	case "bool":
		if v != "true" && v != "false" {
			return "", fmt.Errorf("%s : true ou false attendu", f.Label)
		}
	case "url":
		if _, err := origin(v); err != nil {
			return "", fmt.Errorf("%s : %w", f.Label, err)
		}
	}
	return v, nil
}

// origin is the scheme, host and port of an address, the unit of network
// access: typing an address in a setting approves that origin only.
func origin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return "", errors.New("adresse http ou https attendue, sans identifiant")
	}
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" {
		port = map[string]string{"https": "443", "http": "80"}[u.Scheme]
	}
	if ip, err := netip.ParseAddr(host); err == nil && ip.Is6() {
		host = "[" + ip.String() + "]"
	}
	return u.Scheme + "://" + host + ":" + port, nil
}
