package cli

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/kenyrb974/cairn/adapters/pterodactyl"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/transfer"
	"github.com/kenyrb974/cairn/internal/web"
)

// outsideSources opens the servers of other providers: the page of a
// server on a Pterodactyl or Pelican panel, or the address of an archive.
func outsideSources(tr http.RoundTripper) web.OutsideSource {
	return func(o transfer.Outside) (core.Source, string, error) {
		if transfer.IsSFTP(o.Address) {
			return transfer.NewSFTP(o)
		}
		u, err := url.Parse(o.Address)
		if err != nil || u.Host == "" {
			return nil, "", errors.New("adresse invalide") // the error would show it
		}
		if panel, server, ok := pterodactyl.ServerPage(u); ok {
			if o.Key == "" {
				return nil, "", errors.New("Il faut une clé API du panel de l'autre hébergeur.")
			}
			return pterodactyl.Outside(panel, server, o.Key, tr), u.Host + " · " + server, nil
		}
		return transfer.NewArchive(o.Address, o.Folder, tr), "Archive · " + u.Host, nil
	}
}
