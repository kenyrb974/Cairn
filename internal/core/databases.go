package core

import "context"

// Database is one a panel made for a server, with the way in: Password is
// never shown nor logged.
type Database struct {
	ID       string
	Name     string // on its server, such as s12_plugins
	Host     string
	Port     int
	User     string
	Password string
	Remote   string // from where its account may connect, % for everywhere
	// Postgres: it is PostgreSQL. The others are MySQL or MariaDB.
	Postgres bool
	// Public: its address comes from someone else, and must be on the Internet.
	Public bool
}

// DatabaseSource is a Source that gives the databases of its server.
type DatabaseSource interface {
	Databases(ctx context.Context) ([]Database, error)
}

// DatabaseMaker is a Place where databases can be made.
type DatabaseMaker interface {
	DatabaseSource
	// AddDatabase makes an empty one. The panel may put something before name.
	AddDatabase(ctx context.Context, name, remote string) (Database, error)
	// DeleteDatabase is not an error when it is already gone.
	DeleteDatabase(ctx context.Context, id string) error
}
