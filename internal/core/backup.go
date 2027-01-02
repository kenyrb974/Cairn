package core

import (
	"context"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"
)

// BackupStatus is the state of one backup.
type BackupStatus string

const (
	BackupOK      BackupStatus = "ok"
	BackupFailed  BackupStatus = "failed"
	BackupRunning BackupStatus = "running"
)

// Backup is one backup file or snapshot, wherever it is stored. Cairn only
// lists backups: it never creates, restores or deletes one.
type Backup struct {
	// Ref.System is the source type ("gdrive", "s3", "pbs", ...), Ref.ID
	// the native identifier (object key, file id, volid, uuid...).
	Ref       SourceRef    `json:"ref"`
	Name      string       `json:"name"`
	Location  string       `json:"location,omitempty"` // folder, bucket, datastore, storage
	Size      int64        `json:"size"`
	CreatedAt time.Time    `json:"created_at"`
	Status    BackupStatus `json:"status"`
	// Verified is "ok" or "failed" when the system checks its backups
	// (Proxmox Backup Server), empty otherwise.
	Verified  string `json:"verified,omitempty"`
	Protected bool   `json:"protected,omitempty"`
	Encrypted bool   `json:"encrypted,omitempty"`
	// Hint says what the backup is for, as the source knows it. LinkBackups
	// turns it into Target.
	Hint   BackupHint `json:"hint,omitzero"`
	Target *SourceRef `json:"target,omitempty"`
}

// BackupReader is a source that can give the files it lists, to put them
// back on a server.
type BackupReader interface {
	// OpenBackup gives the bytes from..to of a file, or everything after from
	// when to is 0. id is the one of its reference.
	OpenBackup(ctx context.Context, id string, from, to int64) (BackupPart, error)
}

// ErrBackupGone: listed at the last inventory, deleted since.
var ErrBackupGone = errors.New("cette sauvegarde n'est plus dans son stockage")

type BackupPart struct {
	Body io.ReadCloser
	Size int64  // of the whole file
	Mark string // changes with the file
}

// Stored reports whether the files of a server can be put back from it,
// though its panel does not know it: a whole archive that Cairn can read.
func (b Backup) Stored() bool {
	if b.Ref.System != "s3" && b.Ref.System != "gdrive" && b.Ref.System != "dir" || b.Status != BackupOK || b.Failed() || b.Encrypted {
		return false
	}
	name := strings.ToLower(b.Name)
	return !vzdumpName.MatchString(b.Name) && (strings.HasSuffix(name, ".tar.gz") || strings.HasSuffix(name, ".tgz") || strings.HasSuffix(name, ".zip"))
}

// Failed reports whether the backup is unusable: failed, or verified bad.
func (b Backup) Failed() bool { return b.Status == BackupFailed || b.Verified == "failed" }

// Hint kinds.
const (
	HintVMID       = "vmid"        // Proxmox VM or container id
	HintServerUUID = "server-uuid" // panel server uuid
	HintRef        = "ref"         // the whole reference of a VM or server
	HintServerID   = "server-id"   // "system:id" of a panel server without uuid
)

// BackupHint identifies the target of a backup. Instance, when set, is the
// configured name of the source that owns the target (the "link" option).
type BackupHint struct {
	Kind     string `json:"kind,omitempty"`
	ID       string `json:"id,omitempty"`
	Instance string `json:"instance,omitempty"`
}

// BackupSource is implemented by collectors that list backups.
type BackupSource interface {
	// MaxAge is how old the newest backup may be before it is reported.
	// Zero means the default (DefaultBackupMaxAge).
	MaxAge() time.Duration
}

// DefaultBackupMaxAge suits a daily backup with some margin.
const DefaultBackupMaxAge = 48 * time.Hour

var (
	vzdumpName = regexp.MustCompile(`vzdump-(?:qemu|lxc|openvz)-(\d+)-`)
	uuidRe     = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// GuessHint recognises well-known backup names in a file path:
//   - vzdump-qemu-100-2026_12_14-03_00_02.vma.zst (Proxmox vzdump), also
//     when copied to another storage (rclone, Drive, S3);
//   - <server uuid>/<backup uuid>.tar.gz (Wings S3 backups).
//
// link is the configured target source, if any.
func GuessHint(path, link string) BackupHint {
	base := path[strings.LastIndex(path, "/")+1:]
	if m := vzdumpName.FindStringSubmatch(base); m != nil {
		return BackupHint{Kind: HintVMID, ID: m[1], Instance: link}
	}
	parts := strings.Split(path, "/")
	for _, p := range parts[:len(parts)-1] {
		if uuidRe.MatchString(p) {
			return BackupHint{Kind: HintServerUUID, ID: strings.ToLower(p), Instance: link}
		}
	}
	return BackupHint{}
}

// LinkBackups sets Target on each backup whose hint matches exactly one
// VM or server. An ambiguous hint is left unlinked.
func LinkBackups(inv *Inventory) {
	find := hintTargets(inv)
	for i := range inv.Backups {
		if t, ok := find(inv.Backups[i].Hint); ok {
			inv.Backups[i].Target = &t
		}
	}
}

// hintTargets returns what finds the one VM or server a hint names.
func hintTargets(inv *Inventory) func(BackupHint) (SourceRef, bool) {
	vms := map[string][]SourceRef{}
	for _, v := range inv.VMs {
		vms[v.Ref.ID] = append(vms[v.Ref.ID], v.Ref)
	}
	refs := map[string][]SourceRef{}
	for _, v := range inv.VMs {
		refs[v.Ref.String()] = []SourceRef{v.Ref}
	}
	uuids, ids := map[string][]SourceRef{}, map[string][]SourceRef{}
	for _, s := range inv.Servers {
		refs[s.Ref.String()] = []SourceRef{s.Ref}
		id := s.Ref.System + ":" + s.Ref.ID
		ids[id] = append(ids[id], s.Ref)
		if s.UUID != "" {
			k := strings.ToLower(s.UUID)
			uuids[k] = append(uuids[k], s.Ref)
		}
	}
	return func(h BackupHint) (SourceRef, bool) {
		var cands []SourceRef
		switch h.Kind {
		case HintVMID:
			cands = vms[h.ID]
		case HintServerUUID:
			cands = uuids[strings.ToLower(h.ID)]
		case HintServerID:
			cands = ids[h.ID]
		case HintRef:
			cands = refs[h.ID]
		}
		var match []SourceRef
		for _, c := range cands {
			if h.Instance == "" || c.Instance == h.Instance {
				match = append(match, c)
			}
		}
		if len(match) != 1 {
			return SourceRef{}, false
		}
		return match[0], true
	}
}

// BackupCoverage is the newest backup of one target.
type BackupCoverage struct {
	Target  SourceRef     `json:"target"`
	Name    string        `json:"name"`
	Kind    string        `json:"kind"` // "vm", "ct" or "server"
	Count   int           `json:"count"`
	Last    *Backup       `json:"last,omitempty"`
	LastOK  *Backup       `json:"last_ok,omitempty"`
	MaxAge  time.Duration `json:"max_age"`
	Covered bool          `json:"covered"` // the target's source has backups at all
}

// Coverage lists, for each VM (templates excluded) and each panel server,
// its newest backup and newest good backup. A target counts as covered
// when at least one backup is linked to a target of the same source
// instance: only then is a missing backup meaningful. It does not when its
// own backups could not be read and no recent one is known from elsewhere.
func Coverage(inv *Inventory) []BackupCoverage {
	maxAge := map[string]time.Duration{}
	for _, s := range inv.Sources {
		if s.Kind == KindBackup {
			maxAge[s.Name] = s.MaxAge
		}
	}
	per := map[string]*BackupCoverage{}
	instances := map[string]time.Duration{} // target system:instance -> allowed age
	var out []BackupCoverage
	for _, v := range inv.VMs {
		if v.Template {
			continue
		}
		kind := "vm"
		if v.Kind == "lxc" {
			kind = "ct"
		}
		out = append(out, BackupCoverage{Target: v.Ref, Name: v.Name, Kind: kind})
	}
	for _, s := range inv.Servers {
		out = append(out, BackupCoverage{Target: s.Ref, Name: s.Name, Kind: "server"})
	}
	for i := range out {
		per[out[i].Target.String()] = &out[i]
	}
	for i := range inv.Backups {
		b := &inv.Backups[i]
		if b.Target == nil {
			continue
		}
		c := per[b.Target.String()]
		if c == nil {
			continue
		}
		age := maxAge[b.Ref.Instance]
		if age <= 0 {
			age = DefaultBackupMaxAge
		}
		key := b.Target.System + ":" + b.Target.Instance
		if age > instances[key] {
			instances[key] = age
		}
		c.Count++
		if c.Last == nil || b.CreatedAt.After(c.Last.CreatedAt) {
			c.Last = b
		}
		if !b.Failed() && b.Status == BackupOK && (c.LastOK == nil || b.CreatedAt.After(c.LastOK.CreatedAt)) {
			c.LastOK = b
		}
	}
	for i := range out {
		key := out[i].Target.System + ":" + out[i].Target.Instance
		if age, ok := instances[key]; ok {
			out[i].Covered = true
			out[i].MaxAge = age
		}
	}
	find := hintTargets(inv)
	for _, h := range inv.UnreadBackups {
		if t, ok := find(h); ok {
			if c := per[t.String()]; c != nil && c.Stale(inv.CollectedAt) {
				c.Covered, c.MaxAge = false, 0
			}
		}
	}
	return out
}

// Stale reports whether the newest good backup is missing or older than
// the allowed age at time now.
func (c BackupCoverage) Stale(now time.Time) bool {
	return c.Covered && (c.LastOK == nil || now.Sub(c.LastOK.CreatedAt) > c.MaxAge)
}
