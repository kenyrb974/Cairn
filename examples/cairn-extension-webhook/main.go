// Command webhook sends each event of Cairn to one address, as JSON:
//
//	POST <url>
//	X-Cairn-Event: server.created
//	X-Cairn-Delivery: <id of the event, the same at each attempt>
//	X-Cairn-Signature: sha256=<HMAC-SHA256 of the body, in hexadecimal>
//
// Any answer but 2xx makes Cairn send the event again, four times in all.
package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/kenyrb974/cairn/sdk"
	"github.com/kenyrb974/cairn/sdk/protocol"
)

func main() {
	sdk.Run(sdk.Extension{Start: start, Event: send})
}

func start(_ context.Context, c *sdk.Cairn) error {
	if len(c.Config("secret")) < 16 {
		return errors.New("secret : 16 caractères au moins")
	}
	return nil
}

func send(ctx context.Context, c *sdk.Cairn, e protocol.Event) error {
	body, err := json.Marshal(e)
	if err != nil {
		return err
	}
	mac := hmac.New(sha256.New, []byte(c.Config("secret")))
	mac.Write(body)
	res, err := c.Fetch(ctx, protocol.FetchParams{Method: "POST", URL: c.Config("url"), Body: string(body), Headers: map[string]string{
		"Content-Type":      "application/json",
		"X-Cairn-Event":     e.Type,
		"X-Cairn-Delivery":  e.ID,
		"X-Cairn-Signature": "sha256=" + hex.EncodeToString(mac.Sum(nil)),
	}})
	if err != nil {
		return err
	}
	if res.Status < 200 || res.Status > 299 {
		return fmt.Errorf("the receiver answered %d", res.Status)
	}
	return nil
}
