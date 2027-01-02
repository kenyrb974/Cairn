package portal

import (
	"context"
	"testing"
	"time"
)

// A server being installed, or whose installation failed, says so to its
// customer, and a service without a public address does not show an empty cell.
func TestInstallationState(t *testing.T) {
	b := newBench(t)
	alice := b.as("alice")
	page := "/services/" + serviceID("100")
	for state, want := range map[string]string{"": "", "installing": "Installation en cours", "install_failed": "Échec de l&#39;installation"} {
		b.later(time.Minute) // the pages keep the inventory for a moment
		inv := inventory(b.now())
		inv.Servers[0].Installation, inv.Servers[0].Endpoints = state, nil
		b.must(b.st.SaveInventory(context.Background(), inv))
		_, body, _ := alice.get(page)
		contains(t, state, body, "srv-alice", want)
		if state == "" {
			lacks(t, page, body, "nstallation")
		}
		_, body, _ = alice.get("/services")
		contains(t, "/services", body, "Aucune adresse publique publiée")
	}
}
