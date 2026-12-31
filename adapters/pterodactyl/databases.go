package pterodactyl

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/httpx"
)

// anyID is a word on Pterodactyl and a number on Pelican.
type anyID string

func (i *anyID) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, (*string)(i))
	}
	var n json.Number
	err := json.Unmarshal(b, &n)
	*i = anyID(n)
	return err
}

type databaseItem struct {
	Attributes struct {
		ID   anyID `json:"id"`
		Host struct {
			Address string `json:"address"`
			Port    int    `json:"port"`
		} `json:"host"`
		Name          string `json:"name"`
		User          string `json:"username"`
		From          string `json:"connections_from"`
		Relationships struct {
			Password struct {
				Attributes struct {
					Password string `json:"password"`
				} `json:"attributes"`
			} `json:"password"`
		} `json:"relationships"`
	} `json:"attributes"`
}

func (i databaseItem) database() core.Database {
	at := i.Attributes
	return core.Database{ID: string(at.ID), Name: at.Name, Host: at.Host.Address, Port: at.Host.Port, User: at.User, Password: at.Relationships.Password.Attributes.Password, Remote: at.From}
}

func (p *place) Databases(ctx context.Context) ([]core.Database, error) {
	var list struct {
		Data []databaseItem `json:"data"`
	}
	if err := p.a.power.GetJSON(ctx, p.url("/databases?include=password"), &list); err != nil {
		return nil, err
	}
	var out []core.Database
	for _, i := range list.Data {
		out = append(out, i.database())
	}
	return out, nil
}

func (p *place) AddDatabase(ctx context.Context, name, remote string) (core.Database, error) {
	var made databaseItem
	if err := p.a.power.Post(ctx, p.url("/databases"), map[string]any{"database": name, "remote": remote}, &made); err != nil {
		return core.Database{}, err
	}
	if made.Attributes.ID == "" {
		return core.Database{}, errors.New("the panel gave no database")
	}
	return made.database(), nil
}

func (p *place) DeleteDatabase(ctx context.Context, id string) error {
	err := p.a.power.Delete(ctx, p.url("/databases/"+url.PathEscape(id)))
	var se *httpx.StatusError
	if errors.As(err, &se) && se.Code == http.StatusNotFound {
		return nil
	}
	return err
}
