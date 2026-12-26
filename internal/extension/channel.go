package extension

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/store"
)

// A channel is how early an installation takes the versions of an
// extension. The version number tells which one a release belongs to: 1.2.0
// is stable, 1.2.0-beta.1 and 1.2.0-rc.1 are for beta, and any other suffix
// is for dev. A channel also takes what the calmer ones do.
const (
	ChannelStable = ""
	ChannelBeta   = "beta"
	ChannelDev    = "dev"
)

var Channels = []string{ChannelStable, ChannelBeta, ChannelDev}

func channelOf(v Semver) string {
	label, _, _ := strings.Cut(v.Pre, ".")
	switch strings.ToLower(strings.TrimRight(label, "0123456789")) {
	case "":
		if v.Pre == "" {
			return ChannelStable
		}
	case "beta", "rc":
		return ChannelBeta
	}
	return ChannelDev
}

func follows(channel string, v Semver) bool {
	return slices.Index(Channels, channelOf(v)) <= slices.Index(Channels, channel)
}

// SetChannel chooses which updates are offered. It installs nothing.
func (a *Admin) SetChannel(ctx context.Context, actor, id, channel string) error {
	if !slices.Contains(Channels, channel) {
		return errors.New("canal inconnu : attendu stable, beta ou dev")
	}
	name := channel
	if name == ChannelStable {
		name = "stable"
	}
	return a.audited(ctx, actor, "channel", id, name, func() error {
		_, err := change(ctx, a.Store, id, func(e *store.Extension) error { e.Channel = channel; return nil })
		return err
	})
}
