package tenant

import (
	"time"

	"github.com/kenyrb974/cairn/sdk/protocol"
)

// Notice is what an extension tells one customer. The console writes it, the
// portal shows it among the notifications and sends it as the customer chose.
type Notice struct {
	ID        string            `bson:"id"` // of the extension, the customer and the key: told once
	Extension string            `bson:"extension"`
	Customer  string            `bson:"customer"` // SourceRef string
	Title     map[string]string `bson:"title"`    // by language
	Body      map[string]string `bson:"body,omitempty"`
	Tone      string            `bson:"tone"`              // ok, info, warn, bad
	Service   string            `bson:"service,omitempty"` // Service.ID
	Link      *protocol.Link    `bson:"link,omitempty"`
	At        time.Time         `bson:"at"`
	ExpiresAt time.Time         `bson:"expires_at"` // then it is deleted
}

const (
	NoticeTTL = 30 * 24 * time.Hour
	// MaxNotices are read for a customer, the newest ones.
	MaxNotices = 200
)

// NoticeID is the same for the same thing told again.
func NoticeID(extension, customer, key string) string {
	return Hash("notice|" + extension + "|" + customer + "|" + key)[:32]
}
