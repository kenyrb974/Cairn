package config

import (
	"path/filepath"
	"testing"
)

// The example file must stay valid, alerts included.
func TestExampleConfigLoads(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "cairn.example.json"), func(k string) string {
		if k == "CAIRN_DISCORD_WEBHOOK" {
			return "https://discord.com/api/webhooks/1/x"
		}
		return "x"
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.Alerts == nil || len(c.Alerts.Notifiers()) != 3 {
		t.Errorf("alerts in the example: %+v", c.Alerts)
	}
}
