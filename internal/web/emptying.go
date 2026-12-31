package web

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/kenyrb974/cairn/internal/capacity"
	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/metrics"
	"github.com/kenyrb974/cairn/internal/store"
)

// The machines that do little, and where their servers would go if one of
// them was emptied. Cairn only plans here: each copy is started, checked
// and confirmed by a person on the pages of the transfers.

const (
	emptyingPath = "/infra/a-vider"
	quietDays    = 30
	quietLeast   = 7 * 24 // hours measured before a machine is judged
	// A machine is little used under both averages.
	quietCPU, quietMemory = 20, 50
)

type quietRow struct {
	Name, URL    string
	CPU, CPUMax  string
	Memory, Peak string
	Disk         string
	Days         int
}

type emptyRow struct {
	Node         core.Node
	Memory, Disk gauge
	Servers      int
	Fits         bool // every server has a place elsewhere
	Left         int
	Old          bool // the inventory does not say the sizes
	Cost         finance.Cents
	URL          string
	Open         bool
}

type moveRow struct {
	Server       core.Server
	Memory, Disk string
	To           core.Node
	Copy, Why    string
}

type emptyTarget struct {
	Node         core.Node
	Servers      int
	Memory, Disk gauge
	Was          string
}

type emptyingData struct {
	Error       string
	Reserve     string
	Rows        []emptyRow
	Quiet       []quietRow
	Measured    int // machines with enough measures
	QuietCPU    int
	QuietMemory int
	Days        int
	Node        *emptyRow
	Moves       []moveRow
	Left        []moveRow
	Targets     []emptyTarget
	Copies      bool
}

func (s *Server) emptying(w http.ResponseWriter, r *http.Request) {
	ix, snap := s.load(w, r)
	if ix == nil {
		return
	}
	qv, status := r.URL.Query(), http.StatusOK
	d := emptyingData{Reserve: cmp.Or(strings.TrimSpace(qv.Get("reserve")), strconv.Itoa(defaultReserve)), QuietCPU: quietCPU, QuietMemory: quietMemory, Days: quietDays}
	reserve, err := strconv.Atoi(d.Reserve)
	if err != nil || reserve < 0 || reserve > 50 {
		d.Error, status, reserve = "Écris un nombre entier de 0 à 50 pour la place à garder libre.", http.StatusBadRequest, defaultReserve
	}
	costs := map[string]finance.Cents{}
	if viewerOf(r).CanRead(store.PermFinance) {
		if st, err := s.settings(); err == nil && st != nil {
			for _, c := range st.Nodes {
				if c.Inventory != "" && (c.Until.IsZero() || !c.Until.Before(s.today().Time)) {
					costs[c.Inventory] += c.Monthly()
				}
			}
		}
	}
	asked := qv.Get("node")
	for _, n := range ix.inv.Nodes {
		if ix.kinds[n.Ref.Instance] != core.KindPanel || n.Resources == nil {
			continue
		}
		p, ref := capacity.Empty(ix.inv, n, float64(reserve)), n.Ref.String()
		row := emptyRow{Node: n, Memory: newGauge(n.Resources.MemorySold, n.Resources.MemoryLimit), Disk: newGauge(n.Resources.DiskSold, n.Resources.DiskLimit),
			Servers: len(p.Moves) + len(p.Left), Fits: p.All(), Left: len(p.Left), Cost: costs[ref], Open: ref == asked,
			Old: slices.ContainsFunc(p.Left, func(l capacity.Left) bool { return l.Why == capacity.LeftUnknown }),
			URL: emptyingPath + "?" + url.Values{"node": {ref}, "reserve": {strconv.Itoa(reserve)}}.Encode() + "#plan"}
		d.Rows = append(d.Rows, row)
		if row.Open {
			d.Node = &row
			s.emptyPlan(&d, r, p)
		}
	}
	if asked != "" && d.Node == nil {
		s.notFound(w, r)
		return
	}
	slices.SortStableFunc(d.Rows, func(a, b emptyRow) int { // the easiest to empty on top
		if a.Fits != b.Fits {
			if a.Fits {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(max(a.Memory.Pct, a.Disk.Pct), max(b.Memory.Pct, b.Disk.Pct)), strings.Compare(a.Node.Name, b.Node.Name))
	})
	s.quietMachines(&d, r)
	s.render(w, r, status, "emptying", view{Title: "Machines à vider", Nav: "emptying", Snapshot: snap, Data: d})
}

func (s *Server) emptyPlan(d *emptyingData, r *http.Request, p capacity.EmptyPlan) {
	copies := s.Jobs != nil && viewerOf(r).CanWrite(store.PermInfra)
	line := func(x core.Server) moveRow {
		m := moveRow{Server: x}
		if x.Size != nil {
			m.Memory, m.Disk = sizeOrNone(x.Size.Memory), sizeOrNone(x.Size.Disk)
		}
		return m
	}
	for _, x := range p.Moves {
		m := line(x.Server)
		m.To = x.To
		if copies {
			if _, ok := s.builder(x.Server.Ref); ok {
				m.Copy, d.Copies = buildPath+"?"+url.Values{"source": {x.Server.Ref.String()}, "node": {x.To.Ref.ID}}.Encode(), true
			}
		}
		d.Moves = append(d.Moves, m)
	}
	for _, x := range p.Left {
		m := line(x.Server)
		m.Why = map[string]string{
			capacity.LeftUnknown:   "Taille inconnue",
			capacity.LeftUnlimited: "Sans limite sur le panel : il peut remplir n'importe quelle machine",
			capacity.LeftNoRoom:    "Aucune autre machine de ce panel n'a la place",
		}[x.Why]
		d.Left = append(d.Left, m)
	}
	for _, t := range p.Targets {
		d.Targets = append(d.Targets, emptyTarget{Node: t.Node, Servers: t.Servers, Memory: newGauge(t.After.Memory, t.After.MemoryLimit), Disk: newGauge(t.After.Disk, t.After.DiskLimit),
			Was: fmt.Sprintf("avant : %s Go de mémoire, %s Go de disque", gb(t.Before.Memory), gb(t.Before.Disk))})
	}
}

func sizeOrNone(mib int64) string {
	if mib == 0 {
		return "—"
	}
	return gb(mib) + " Go"
}

// quietMachines lists the hosts whose processor and memory were both little
// used over the last weeks. The peak is there to see: a machine asleep all
// day may be busy every evening.
func (s *Server) quietMachines(d *emptyingData, r *http.Request) {
	ms, ok := s.Store.(metrics.Store)
	if !ok {
		return
	}
	now := s.Now()
	list, err := ms.UsageNow(r.Context(), now.Add(-metrics.KeepRecent))
	if err != nil {
		s.Logf("web: emptying: %v", err)
		return
	}
	for _, x := range list {
		if x.Kind != core.UsageNode {
			continue
		}
		points, err := ms.UsageHistory(r.Context(), x.Ref.String(), now.AddDate(0, 0, -quietDays), true)
		if err != nil {
			s.Logf("web: emptying: %v", err)
			return
		}
		var cpu, mem, cpuMax, memMax float64
		hours := 0
		for _, p := range points {
			if p.CPU == nil || p.Memory == nil {
				continue
			}
			hours++
			cpu, mem = cpu+p.CPU.Avg, mem+p.Memory.Avg
			cpuMax, memMax = max(cpuMax, p.CPU.Max), max(memMax, p.Memory.Max)
		}
		if hours < quietLeast {
			continue
		}
		d.Measured++
		cpu, mem = cpu/float64(hours), mem/float64(hours)
		if cpu >= quietCPU || mem >= quietMemory {
			continue
		}
		row := quietRow{Name: cmp.Or(x.Name, x.Ref.ID), URL: performancePath + "/" + refURL(x.Ref), CPU: pctText(cpu), CPUMax: pctText(cpuMax), Memory: pctText(mem), Peak: pctText(memMax), Disk: "—", Days: (hours + 23) / 24}
		if x.Disk != nil {
			row.Disk = pctText(*x.Disk)
		}
		d.Quiet = append(d.Quiet, row)
	}
	slices.SortStableFunc(d.Quiet, func(a, b quietRow) int { return strings.Compare(a.Name, b.Name) })
}
