package core

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"strings"

	"github.com/kenyrb974/cairn/internal/httpx"
)

// unreachable tells an outage of a source (no answer, server error) from a
// refusal (token, rights, unexpected data), which says nothing about it.
func unreachable(err error) bool {
	var refused *httpx.StatusError
	if errors.As(err, &refused) {
		return refused.Code >= 500
	}
	var cert *tls.CertificateVerificationError
	if errors.As(err, &cert) {
		return false // it answered: Cairn does not trust it
	}
	var network net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.As(err, &network) && !errors.Is(err, context.Canceled)
}

// NodeVM finds the VM or container a panel node (Wings) runs on: its name
// equals the node name or the first label of its FQDN, case-insensitive,
// and only when exactly one VM matches.
func NodeVM(n Node, vms []VM) (VM, bool) {
	host, _, _ := strings.Cut(n.FQDN, ".")
	var found VM
	count := 0
	for _, v := range vms {
		if v.Template || v.Name == "" || !strings.EqualFold(v.Name, n.Name) && !strings.EqualFold(v.Name, host) {
			continue
		}
		found = v
		count++
	}
	return found, count == 1
}
