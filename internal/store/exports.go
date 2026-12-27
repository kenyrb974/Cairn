package store

import "time"

// Export is a whole copy of the files of a server, kept by its panel until
// a person has downloaded it and deletes it. The server is only read.
type Export struct {
	ID        string    `json:"id" bson:"_id"`
	Rev       int       `json:"rev" bson:"rev"`
	Server    string    `json:"server" bson:"server"` // its reference
	Name      string    `json:"name" bson:"name"`
	By        string    `json:"by" bson:"by"`
	CreatedAt time.Time `json:"created_at" bson:"created_at"`
	State     string    `json:"state" bson:"state"`
	Snapshot  string    `json:"snapshot,omitempty" bson:"snapshot,omitempty"` // on the panel
	// What reading the whole archive found.
	Files int   `json:"files,omitempty" bson:"files,omitempty"`
	Bytes int64 `json:"bytes,omitempty" bson:"bytes,omitempty"`
	// The archive itself, as downloaded: absent from the oldest exports.
	Size int64  `json:"size,omitempty" bson:"size,omitempty"`
	Sum  string `json:"sum,omitempty" bson:"sum,omitempty"` // SHA-256, in hexadecimal
	// Keep is how many days it stays once ready, 0 until someone deletes it.
	Keep      int        `json:"keep,omitempty" bson:"keep,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty" bson:"expires_at,omitempty"`
	Databases int        `json:"databases,omitempty" bson:"databases,omitempty"` // left out
	// WithDatabases: written as files on the server, in Folder, for as long as
	// the archive is made. DumpSum tells whether the archive holds them.
	WithDatabases bool           `json:"with_databases,omitempty" bson:"with_databases,omitempty"`
	Folder        string         `json:"folder,omitempty" bson:"folder,omitempty"` // to remove from the server
	DumpSum       string         `json:"dump_sum,omitempty" bson:"dump_sum,omitempty"`
	Dumps         []ExportedBase `json:"dumps,omitempty" bson:"dumps,omitempty"`
	DeletedBy     string         `json:"deleted_by,omitempty" bson:"deleted_by,omitempty"`
	DeletedAt     *time.Time     `json:"deleted_at,omitempty" bson:"deleted_at,omitempty"`
}

// ExportedBase is a database of the server, in the archive when Problem is "".
type ExportedBase struct {
	Name    string `json:"name" bson:"name"`
	Tables  int    `json:"tables,omitempty" bson:"tables,omitempty"`
	Rows    int64  `json:"rows,omitempty" bson:"rows,omitempty"`
	Problem string `json:"problem,omitempty" bson:"problem,omitempty"`
	Left    string `json:"left,omitempty" bson:"left,omitempty"` // what is missing from it
}

// States of an export.
const (
	ExportMaking  = "making" // or stopped halfway: its job says
	ExportReady   = "ready"
	ExportDeleted = "deleted"
)

func (e Export) Open() bool { return e.State != ExportDeleted }
