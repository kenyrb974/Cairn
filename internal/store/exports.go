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
	Files     int        `json:"files,omitempty" bson:"files,omitempty"`
	Bytes     int64      `json:"bytes,omitempty" bson:"bytes,omitempty"`
	Databases int        `json:"databases,omitempty" bson:"databases,omitempty"` // left out
	DeletedBy string     `json:"deleted_by,omitempty" bson:"deleted_by,omitempty"`
	DeletedAt *time.Time `json:"deleted_at,omitempty" bson:"deleted_at,omitempty"`
}

// States of an export.
const (
	ExportMaking  = "making" // or stopped halfway: its job says
	ExportReady   = "ready"
	ExportDeleted = "deleted"
)

func (e Export) Open() bool { return e.State != ExportDeleted }
