package store

import (
	"context"
	"errors"
	"time"
)

// CloudflareAccount is a Cloudflare access linked from the console. Its
// token is sealed (package secret) before it gets here: the store never
// sees it in clear, and it is never serialised to JSON.
type CloudflareAccount struct {
	Name        string    `json:"name" bson:"name"` // source name, unique
	SealedToken string    `json:"-" bson:"sealed_token"`
	Accounts    []string  `json:"accounts" bson:"accounts"`
	Zones       []string  `json:"zones" bson:"zones"`
	Tunnels     bool      `json:"tunnels" bson:"tunnels"` // the token could read them when it was linked
	CreatedAt   time.Time `json:"created_at" bson:"created_at"`
	CreatedBy   string    `json:"created_by" bson:"created_by"`
}

// HostLink attaches a hostname to a service by hand.
type HostLink struct {
	Host    string    `json:"host" bson:"host"`       // lower case, unique
	Service string    `json:"service" bson:"service"` // SourceRef string
	By      string    `json:"by" bson:"by"`
	At      time.Time `json:"at" bson:"at"`
}

// NetworkStore keeps what operators set in the network space.
type NetworkStore interface {
	CloudflareAccounts(ctx context.Context) ([]CloudflareAccount, error)
	AddCloudflareAccount(ctx context.Context, a CloudflareAccount) error // ErrAccountExists
	DeleteCloudflareAccount(ctx context.Context, name string) error      // ErrNotFound
	HostLinks(ctx context.Context) ([]HostLink, error)
	SetHostLink(ctx context.Context, l HostLink) error
	DeleteHostLink(ctx context.Context, host string) error // no error when absent
}

var ErrAccountExists = errors.New("a Cloudflare account with this name already exists")

// ManualHosts are the links by hostname, as core.ResolveHosts takes them.
func ManualHosts(links []HostLink) map[string]string {
	out := map[string]string{}
	for _, l := range links {
		out[l.Host] = l.Service
	}
	return out
}
