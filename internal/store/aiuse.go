package store

import (
	"context"
	"time"
)

const (
	AIRunning = "running" // sent, no answer yet: the tokens are a guess
	AIDone    = "done"
	AIFailed  = "failed"
)

// AIUseAge is how long a request to the AI provider stays in the log.
const AIUseAge = 400 * 24 * time.Hour

// AIUse is one request sent to the AI provider: who, where to and how much,
// never the text.
type AIUse struct {
	ID       string    `json:"id" bson:"_id"`
	At       time.Time `json:"at" bson:"at"`
	Account  string    `json:"account" bson:"account"`
	Provider string    `json:"provider" bson:"provider"`
	Model    string    `json:"model" bson:"model"`
	Test     bool      `json:"test,omitempty" bson:"test,omitempty"`     // sent from the settings page
	Target   string    `json:"target,omitempty" bson:"target,omitempty"` // reference of the object, may be empty
	State    string    `json:"state" bson:"state"`
	In       int       `json:"in" bson:"in"` // tokens read
	Out      int       `json:"out" bson:"out"`
	Guessed  bool      `json:"guessed,omitempty" bson:"guessed,omitempty"` // counted by Cairn, not by the provider
}

// AITotal sums the requests of one account to one model.
type AITotal struct {
	Account  string `bson:"account"`
	Provider string `bson:"provider"`
	Model    string `bson:"model"`
	Requests int    `bson:"requests"`
	In       int    `bson:"in"`
	Out      int    `bson:"out"`
	Guessed  int    `bson:"guessed"` // requests counted by Cairn
}

// AIUsage keeps the log of the requests to the AI provider.
type AIUsage interface {
	AddAIUse(ctx context.Context, u AIUse) error
	// EndAIUse writes the state and the tokens of a request that was added.
	EndAIUse(ctx context.Context, id, state string, in, out int, guessed bool) error
	AIUses(ctx context.Context, limit int) ([]AIUse, error) // newest first
	AITotals(ctx context.Context, from, to time.Time) ([]AITotal, error)
}
