package store

import (
	"context"
	"time"
)

// Instance is a Cairn that uses this database. With two of them on two
// machines, one does the background work and the other one waits.
type Instance struct {
	ID      string    `json:"id" bson:"id"`
	Host    string    `json:"host" bson:"host"`
	Version string    `json:"version" bson:"version"`
	Started time.Time `json:"started_at" bson:"started_at"`
	Seen    time.Time `json:"seen_at" bson:"at"`
	Active  bool      `json:"active" bson:"-"` // does the background work
}

type InstanceStore interface {
	// Instances lists those that gave a sign lately, the active one first.
	Instances(ctx context.Context) ([]Instance, error)
}
