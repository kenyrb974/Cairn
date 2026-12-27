package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/config"
	"github.com/kenyrb974/cairn/internal/secret"
	"github.com/kenyrb974/cairn/internal/store/mongostore"
)

// portalSafety looks at what a flaw in the portal would open. The portal is
// the only part of Cairn on the internet: it must not hold the keys of the
// console, nor an account of the database that reads more than its pages.
// strict refuses to start; otherwise (a trial on this machine) it only says.
func portalSafety(env Env, configPath string, st any, strict bool, logf func(string, ...any)) error {
	var found []string
	if env.Getenv(secret.KeyEnv) != "" {
		found = append(found, secret.KeyEnv+" is set: it is the key of the console, remove it from the environment of the portal")
	}
	key := filepath.Join(filepath.Dir(configPath), "cairn.key")
	if f, err := os.Open(key); err == nil {
		f.Close()
		found = append(found, key+" can be read: run the portal under its own system account and folder (deploy/systemd/cairn-portal.service)")
	}
	if env.Getenv(config.PortalURIEnv) != "" && env.Getenv(config.MongoEnv) != "" {
		found = append(found, config.MongoEnv+" is set: it is the MongoDB account of the console, remove it from the environment of the portal")
	}
	if m, ok := st.(interface {
		PortalReach(context.Context) (mongostore.Reach, error)
	}); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		r, err := m.PortalReach(ctx)
		if n := len(r.Missing); n > 0 {
			logf("il manque %d droit(s) au compte MongoDB de l'espace client (%s) : relance deploy/mongo-portal.js de cette version", n, strings.Join(r.Missing[:min(3, n)], ", "))
		}
		const fix = "run deploy/mongo-portal.js and put the address of that account in " + config.PortalURIEnv
		switch {
		case err != nil:
			found = append(found, "the rights of the MongoDB account cannot be read: "+err.Error())
		case r.Open:
			found = append(found, "MongoDB does not enforce passwords: turn its access control on, then "+fix)
		case len(r.Extra) > 0:
			found = append(found, "the MongoDB account may do more than the portal needs ("+strings.Join(r.Extra, ", ")+"): "+fix)
		case r.Inventories:
			logf("le compte MongoDB de l'espace client peut encore lire les inventaires entiers : relance deploy/mongo-portal.js")
		}
	}
	if len(found) == 0 {
		return nil
	}
	if strict {
		return errors.New("the customer portal does not start on the network like this:\n  - " + strings.Join(found, "\n  - ") +
			"\nSee docs/PORTAL.md. To serve anyway for the time of a repair: -allow-unsafe")
	}
	for _, f := range found {
		logf("espace client, à corriger avant la mise en ligne : %s", f)
	}
	return nil
}
