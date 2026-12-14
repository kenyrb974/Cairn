// Package config loads cairn.json. Secrets never live in the file: each
// source names the environment variable that holds its token.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/alert"
)

type Source struct {
	Name     string `json:"name"`
	Type     string `json:"type"` // "pterodactyl", "pelican", ...
	URL      string `json:"url"`
	TokenEnv string `json:"token_env"`
	// Account is the Cloudflare account id, needed to list tunnels.
	Account string `json:"account,omitempty"`
	// IdentifierEnv holds the WHMCS API identifier (token_env holds the secret).
	IdentifierEnv string `json:"identifier_env,omitempty"`
	// PanelType tells which panel the services of a billing source live on,
	// when the billing system does not say it (WHMCS).
	PanelType string `json:"panel_type,omitempty"`
	// CAFile is an extra PEM CA for this source (self-signed Proxmox).
	CAFile string `json:"ca_file,omitempty"`

	Token      string `json:"-"` // resolved from TokenEnv, never serialised
	Identifier string `json:"-"` // resolved from IdentifierEnv
}

type Store struct {
	Type         string `json:"type"` // "mongo"
	URIEnv       string `json:"uri_env"`
	Database     string `json:"database"`
	InventoryTTL string `json:"inventory_ttl,omitempty"` // e.g. "720h"; empty keeps forever

	URI string        `json:"-"` // resolved from URIEnv, never serialised
	TTL time.Duration `json:"-"`
}

type Config struct {
	Sources []Source `json:"sources"`
	Store   *Store   `json:"store,omitempty"`
	Mapping string   `json:"mapping,omitempty"` // path to mapping.json
	// Alerts sends anomalies, failed actions and unreachable sources to
	// Discord, Telegram, e-mail or a webhook.
	Alerts *alert.Config `json:"alerts,omitempty"`
}

// Load reads the file, resolves secrets from the environment and validates.
func Load(path string, getenv func(string) string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	var c Config
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	if err := c.resolve(getenv); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) resolve(getenv func(string) string) error {
	var errs []error
	seen := map[string]bool{}
	for i := range c.Sources {
		s := &c.Sources[i]
		if s.Name == "" {
			errs = append(errs, fmt.Errorf("source #%d: missing name", i+1))
			continue
		}
		if seen[s.Name] {
			errs = append(errs, fmt.Errorf("source %q: duplicate name", s.Name))
		}
		seen[s.Name] = true
		if err := checkURL(s.URL); err != nil {
			errs = append(errs, fmt.Errorf("source %q: %w", s.Name, err))
		}
		if s.TokenEnv == "" {
			errs = append(errs, fmt.Errorf("source %q: missing token_env", s.Name))
			continue
		}
		s.Token = getenv(s.TokenEnv)
		if s.Token == "" {
			errs = append(errs, fmt.Errorf("source %q: environment variable %s is empty", s.Name, s.TokenEnv))
		}
		if s.Type == "whmcs" {
			if s.IdentifierEnv == "" {
				errs = append(errs, fmt.Errorf("source %q: whmcs needs identifier_env", s.Name))
			} else if s.Identifier = getenv(s.IdentifierEnv); s.Identifier == "" {
				errs = append(errs, fmt.Errorf("source %q: environment variable %s is empty", s.Name, s.IdentifierEnv))
			}
		}
	}
	if st := c.Store; st != nil {
		switch {
		case st.Type != "mongo":
			errs = append(errs, fmt.Errorf("store: unsupported type %q", st.Type))
		case st.URIEnv == "":
			errs = append(errs, errors.New("store: missing uri_env"))
		default:
			st.URI = getenv(st.URIEnv)
			if st.URI == "" {
				errs = append(errs, fmt.Errorf("store: environment variable %s is empty", st.URIEnv))
			}
		}
		if st.InventoryTTL != "" {
			d, err := time.ParseDuration(st.InventoryTTL)
			if err != nil || d < 0 {
				errs = append(errs, fmt.Errorf("store: invalid inventory_ttl %q", st.InventoryTTL))
			}
			st.TTL = d
		}
	}
	if c.Alerts != nil {
		if err := c.Alerts.Resolve(getenv); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// checkURL refuses plain http except on localhost.
func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid url %q", raw)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		h := u.Hostname()
		if h == "localhost" || h == "127.0.0.1" || h == "::1" {
			return nil
		}
		return fmt.Errorf("url %q must use https", raw)
	default:
		return fmt.Errorf("url %q: unsupported scheme", raw)
	}
}

// LoadMapping reads an optional mapping file: {"service-ref": "server-ref"}.
func LoadMapping(path string) (map[string]string, error) {
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read mapping: %w", err)
	}
	m := map[string]string{}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse mapping: %w", err)
	}
	return m, nil
}
