package web

import (
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
)

// The capacity page answers "can I sell one more, and where do I put it?"
// from the limits given to the servers of each panel node.

const mibPerGB = 1024 // panels count in MiB; hosters say "Go"

// gauge is what was sold of one resource. Pct may exceed 100 (oversold);
// Bar does not.
type gauge struct {
	Label string
	Pct   int
	Bar   barData
}

func newGauge(sold, limit int64) gauge {
	g := gauge{Label: gb(sold) + " / " + gb(limit) + " Go"}
	if limit > 0 {
		g.Pct = int(sold * 100 / limit)
	}
	g.Bar = barData{Pct: min(g.Pct, 100), Tone: capacityTone(g.Pct)}
	return g
}

// gb prints MiB as "Go", with one decimal under 10.
func gb(mib int64) string {
	v := float64(mib) / mibPerGB
	if math.Abs(v) >= 10 || v == math.Trunc(v) {
		return groupDigits(strconv.FormatInt(int64(math.Round(v)), 10))
	}
	return strings.Replace(strconv.FormatFloat(v, 'f', 1, 64), ".", ",", 1)
}

type roomRow struct {
	Node      core.Node
	Known     bool
	Memory    gauge
	Disk      gauge
	FreePorts int
	Fits      int // servers of the asked size
	Best      bool
	left      float64 // share of memory still free after placing one
}

type capacityData struct {
	RAM, Size string // as typed
	Error     string
	Title     string
	KPIs      []kpi
	Rows      []roomRow
	NoRoom    bool
	Unlimited string
	Unknown   bool
}

// sizeParam reads a size in GB ("4", "0,5") and returns MiB.
func sizeParam(qv url.Values, key, def string) (string, int64, bool) {
	raw := strings.TrimSpace(qv.Get(key))
	if raw == "" {
		raw = def
	}
	v, err := strconv.ParseFloat(strings.Replace(raw, ",", ".", 1), 64)
	if err != nil || !(v > 0 && v <= 1e6) {
		return raw, 0, false
	}
	return raw, max(1, int64(math.Round(v*mibPerGB))), true
}

func (s *Server) capacity(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	s.render(w, r, http.StatusOK, "capacity", view{Title: "Place restante", Nav: "capacity", Snapshot: snap, Data: ix.room(r.URL.Query())})
}

func (ix *index) room(qv url.Values) capacityData {
	var d capacityData
	var ram, disk int64
	var ok1, ok2 bool
	d.RAM, ram, ok1 = sizeParam(qv, "ram", "4")
	d.Size, disk, ok2 = sizeParam(qv, "disk", "20")
	asked := ok1 && ok2
	if !asked {
		d.Error = "Indique des tailles en Go, par exemple 4 et 20."
	} else {
		d.Title = "Où placer un serveur de " + gb(ram) + " Go de mémoire et " + gb(disk) + " Go de disque"
	}

	var freeRAM, limitRAM, freeDisk, limitDisk int64
	total, unlimited := 0, 0
	for _, n := range ix.inv.Nodes {
		if ix.kinds[n.Ref.Instance] != core.KindPanel {
			continue
		}
		row := roomRow{Node: n, FreePorts: max(0, n.AllocationsTotal-n.AllocationsUsed)}
		res := n.Resources
		if res == nil {
			d.Unknown = true
			d.Rows = append(d.Rows, row)
			continue
		}
		row.Known = true
		row.Memory, row.Disk = newGauge(res.MemorySold, res.MemoryLimit), newGauge(res.DiskSold, res.DiskLimit)
		unlimited += res.Unlimited
		mem, dsk := max(0, res.MemoryLimit-res.MemorySold), max(0, res.DiskLimit-res.DiskSold)
		limitRAM, limitDisk = limitRAM+res.MemoryLimit, limitDisk+res.DiskLimit
		if !n.Maintenance {
			freeRAM, freeDisk = freeRAM+mem, freeDisk+dsk
			if asked {
				row.Fits = int(min(mem/ram, dsk/disk, int64(row.FreePorts)))
				row.left = float64(mem-ram) / float64(res.MemoryLimit)
			}
		}
		total += row.Fits
		d.Rows = append(d.Rows, row)
	}
	// Nodes with room first, the one that keeps the most memory free on top.
	sort.SliceStable(d.Rows, func(i, j int) bool {
		a, b := d.Rows[i], d.Rows[j]
		if (a.Fits > 0) != (b.Fits > 0) {
			return a.Fits > 0
		}
		if a.Fits > 0 && a.left != b.left {
			return a.left > b.left
		}
		return a.Node.Name < b.Node.Name
	})
	if len(d.Rows) == 0 {
		return d
	}
	d.Rows[0].Best = d.Rows[0].Fits > 0
	d.NoRoom = asked && total == 0
	d.KPIs = []kpi{
		{Label: "Mémoire libre", Value: gb(freeRAM) + " Go", Sub: "sur " + gb(limitRAM) + " Go", Icon: "cpu"},
		{Label: "Disque libre", Value: gb(freeDisk) + " Go", Sub: "sur " + gb(limitDisk) + " Go", Icon: "archive"},
	}
	if asked {
		tone := ""
		if total == 0 {
			tone = "bad"
		}
		d.KPIs = append(d.KPIs, kpi{Label: "Serveurs de cette taille", Value: num(total), Sub: "encore vendables, tous nodes confondus", Icon: "server", Tone: tone})
	}
	switch {
	case unlimited == 1:
		d.Unlimited = "1 serveur sans limite de mémoire ou de disque : il ne compte pas dans le total vendu."
	case unlimited > 1:
		d.Unlimited = num(unlimited) + " serveurs sans limite de mémoire ou de disque : ils ne comptent pas dans le total vendu."
	}
	return d
}
