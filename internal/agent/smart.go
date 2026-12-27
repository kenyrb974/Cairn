package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Asking a disk about its health needs root. A service apart does it every
// hour (cairn-agent-smart.service) and leaves the answer in smartFile, which
// the agent reads without any right.
const (
	smartFile = "/run/cairn-agent-smart/drives.json"
	// smartFresh is how long that answer speaks of the present.
	smartFresh = 3 * time.Hour
	// smartWait is how long a disk may take to answer.
	smartWait = 30 * time.Second
)

type driveNote struct {
	At     time.Time `json:"at"`
	Drives []Drive   `json:"drives"`
}

func (r *Reader) drives() []Drive {
	var n driveNote
	if json.Unmarshal([]byte(r.file(smartFile)), &n) != nil {
		return nil
	}
	if age := r.now().Sub(n.At); age > smartFresh || age < -time.Minute {
		return nil
	}
	return n.Drives
}

// SaveDrives asks every disk with smartctl and writes smartFile.
func SaveDrives(ctx context.Context) (int, error) {
	if runtime.GOOS != "linux" {
		return 0, errors.New("the health of the disks is only read on Linux")
	}
	if _, err := exec.LookPath("smartctl"); err != nil {
		return 0, errors.New("smartctl is missing: install the package smartmontools")
	}
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, "smartctl", args...).Output()
	}
	return saveDrives(ctx, run, smartFile, time.Now())
}

func saveDrives(ctx context.Context, run func(context.Context, ...string) ([]byte, error), path string, now time.Time) (int, error) {
	var before driveNote
	if raw, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(raw, &before) // a damaged file is written again
	}
	list, err := askDrives(ctx, run, before.Drives)
	if err != nil {
		return 0, err
	}
	raw, err := json.Marshal(driveNote{At: now.UTC(), Drives: list})
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return 0, err
	}
	// The agent never reads half a file.
	if err := os.WriteFile(path+".new", raw, 0o644); err != nil {
		return 0, err
	}
	return len(list), os.Rename(path+".new", path)
}

type smartReport struct {
	Model  string `json:"model_name"`
	Status *struct {
		Passed bool `json:"passed"`
	} `json:"smart_status"`
	NVMe *struct {
		Used *int `json:"percentage_used"`
	} `json:"nvme_smart_health_information_log"`
	Endurance *struct {
		Used *int `json:"current_percent"`
	} `json:"endurance_used"`
}

// askDrives leaves a sleeping disk asleep: it keeps its last answer, in
// before. A disk that says nothing of its health is left out.
func askDrives(ctx context.Context, run func(context.Context, ...string) ([]byte, error), before []Drive) ([]Drive, error) {
	ask := func(out any, args ...string) error {
		ctx, cancel := context.WithTimeout(ctx, smartWait)
		defer cancel()
		raw, err := run(ctx, append([]string{"--json=c"}, args...)...)
		if len(raw) == 0 && err != nil {
			return err
		}
		return json.Unmarshal(raw, out) // its exit code also tells of old errors
	}
	var scan struct {
		Devices []struct {
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"devices"`
	}
	if err := ask(&scan, "--scan"); err != nil {
		return nil, fmt.Errorf("smartctl --scan: %w", err)
	}
	out := []Drive{}
	for _, dev := range scan.Devices {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		name := strings.TrimPrefix(dev.Name, "/dev/")
		if strings.Contains(dev.Type, ",") { // behind a RAID card, where every disk has the same name
			name += " " + dev.Type
		}
		var r smartReport
		if err := ask(&r, "-n", "standby", "-i", "-H", "-A", "-d", dev.Type, dev.Name); err != nil || r.Status == nil {
			for _, d := range before {
				if d.Name == name {
					out = append(out, d)
				}
			}
			continue
		}
		d := Drive{Name: name, Model: r.Model, Failing: !r.Status.Passed}
		if r.NVMe != nil {
			d.Wear = r.NVMe.Used
		} else if r.Endurance != nil {
			d.Wear = r.Endurance.Used
		}
		out = append(out, d)
	}
	return out, nil
}
