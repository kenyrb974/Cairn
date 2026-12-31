package settings

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/mail"
	"net/netip"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/store"
)

// Entries typed in the console (see core.Manual), and the links between a
// service and a server set by hand. No entry holds a secret: neither a
// root password nor an SSH key belongs here.

const (
	customerPrefix = "manual:customer:"
	machinePrefix  = "manual:machine:"
	servicePrefix  = "manual:service:"
	linkPrefix     = "link:"
	ticketPrefix   = "ticket-link:"
	ownPrefix      = "own-server:"
)

// LinkKey is the setting that links a service, by its reference.
func LinkKey(service string) string { return linkPrefix + service }

// Entry is one entry with its identifier and version.
type Entry[T any] struct {
	ID   string
	V    T
	Meta store.Setting
}

func (e Entry[T]) Ref() core.SourceRef { return core.ManualRef(e.ID) }

type ManualCustomer struct {
	Name  string `json:"name"`
	Email string `json:"email,omitempty"`
}

type ManualMachine struct {
	Name     string        `json:"name"`
	Type     string        `json:"type"`
	Provider string        `json:"provider,omitempty"`
	Address  string        `json:"address,omitempty"`
	Customer string        `json:"customer,omitempty"` // reference, of any system
	Cost     finance.Cents `json:"cost,omitempty"`     // per month
	Since    finance.Date  `json:"since"`              // the cost counts from here
	Renewal  finance.Date  `json:"renewal"`
	Backups  string        `json:"backups,omitempty"`
	Note     string        `json:"note,omitempty"`
}

type ManualService struct {
	Name     string             `json:"name"`
	Product  string             `json:"product,omitempty"`
	Customer string             `json:"customer,omitempty"` // reference, of any system
	Host     string             `json:"host,omitempty"`     // reference of a server or a machine
	Status   core.ServiceStatus `json:"status"`
	Due      finance.Date       `json:"due"`
	IPs      []netip.Addr       `json:"ips,omitempty"`
	Note     string             `json:"note,omitempty"`
}

var MachineTypes = []string{"vps", "dedicated", "web", "other"}

var serviceStatuses = []core.ServiceStatus{core.StatusActive, core.StatusSuspended, core.StatusPending, core.StatusExpired, core.StatusCancelled}

var (
	ErrNoName     = UserError("Il manque le nom.")
	ErrTooLong    = UserError("Un texte est trop long.")
	ErrMachine    = UserError("Choisis le type de machine.")
	ErrStatus     = UserError("Choisis un statut.")
	ErrCost       = UserError("Le coût est illisible : écris par exemple 12,50.")
	ErrCostSince  = UserError("Indique à partir de quand compter ce coût.")
	ErrSameName   = UserError("Une autre machine saisie porte déjà ce nom.")
	ErrCustomer   = UserError("Ce client a encore des services ou des machines saisis à la main : modifie-les ou retire-les d'abord.")
	ErrOwnUse     = UserError("Dis à quoi sert ce serveur : interne, ou environnement de test.")
	ErrMachineUse = UserError("Des services saisis à la main sont encore sur cette machine : modifie-les ou retire-les d'abord.")
)

func (st *State) manual(list []store.Setting, bad func(string, error)) {
	st.Links, st.TicketLinks, st.Own = core.Mapping{}, map[string]string{}, map[string]core.OwnUse{}
	for _, v := range list {
		if id, ok := strings.CutPrefix(v.Key, customerPrefix); ok {
			st.Customers = readEntry(st.Customers, id, v, bad)
		} else if id, ok := strings.CutPrefix(v.Key, machinePrefix); ok {
			st.Machines = readEntry(st.Machines, id, v, bad)
		} else if id, ok := strings.CutPrefix(v.Key, servicePrefix); ok {
			st.Services = readEntry(st.Services, id, v, bad)
		} else if ref, ok := strings.CutPrefix(v.Key, linkPrefix); ok {
			var server string
			if err := json.Unmarshal([]byte(v.Value), &server); err != nil {
				bad(v.Key, err)
				continue
			}
			st.Links[ref] = server
		} else if key, ok := strings.CutPrefix(v.Key, ticketPrefix); ok {
			var customer string
			if err := json.Unmarshal([]byte(v.Value), &customer); err != nil {
				bad(v.Key, err)
				continue
			}
			st.TicketLinks[key] = customer
		} else if ref, ok := strings.CutPrefix(v.Key, ownPrefix); ok {
			var o core.OwnUse
			if err := json.Unmarshal([]byte(v.Value), &o); err != nil {
				bad(v.Key, err)
				continue
			}
			st.Own[ref] = o
		}
	}
	slices.SortStableFunc(st.Customers, func(a, b Entry[ManualCustomer]) int { return byName(a.V.Name, b.V.Name) })
	slices.SortStableFunc(st.Machines, func(a, b Entry[ManualMachine]) int { return byName(a.V.Name, b.V.Name) })
	slices.SortStableFunc(st.Services, func(a, b Entry[ManualService]) int { return byName(a.V.Name, b.V.Name) })
}

func byName(a, b string) int { return cmp.Compare(strings.ToLower(a), strings.ToLower(b)) }

func readEntry[T any](to []Entry[T], id string, v store.Setting, bad func(string, error)) []Entry[T] {
	e := Entry[T]{ID: id, Meta: v}
	if err := json.Unmarshal([]byte(v.Value), &e.V); err != nil {
		bad(v.Key, err)
		return to
	}
	return append(to, e)
}

func find[T any](list []Entry[T], id string) (Entry[T], bool) {
	i := slices.IndexFunc(list, func(e Entry[T]) bool { return e.ID == id })
	if i < 0 {
		return Entry[T]{}, false
	}
	return list[i], true
}

func (st *State) ManualCustomer(id string) (Entry[ManualCustomer], bool) {
	return find(st.Customers, id)
}
func (st *State) ManualMachine(id string) (Entry[ManualMachine], bool) { return find(st.Machines, id) }
func (st *State) ManualService(id string) (Entry[ManualService], bool) { return find(st.Services, id) }

// Manual gives the entries to the inventory. The cost of a machine stays
// out of it: only the finance pages show money.
func (st *State) Manual() core.Manual {
	var m core.Manual
	for _, e := range st.Customers {
		m.Customers = append(m.Customers, core.Customer{Ref: e.Ref(), Name: e.V.Name, Email: e.V.Email})
	}
	for _, e := range st.Machines {
		x := e.V
		m.Nodes = append(m.Nodes, core.Node{Ref: e.Ref(), Name: x.Name, FQDN: x.Address, Machine: &core.Machine{
			Type: x.Type, Provider: x.Provider, CustomerRef: x.Customer, Renewal: x.Renewal.Time, Backups: x.Backups, Note: x.Note}})
	}
	for _, e := range st.Services {
		x := e.V
		m.Services = append(m.Services, core.Service{Ref: e.Ref(), Name: x.Name, Product: x.Product, Status: x.Status, DueDate: x.Due.Time,
			IPs: x.IPs, CustomerRef: x.Customer, HostRef: x.Host, Note: x.Note})
	}
	m.VPS, m.Own = st.Links, st.Own
	m.Ranges, m.Reserved = st.addressBook()
	return m
}

// WithMachineCosts adds the cost of the machines typed in the console to
// the finance settings, for the reports. A machine that the settings
// already name is not counted twice. f is not changed.
func (st *State) WithMachineCosts(f *finance.Settings) *finance.Settings {
	if f == nil {
		return nil
	}
	out := *f
	out.Nodes = slices.Clone(f.Nodes)
	for _, e := range st.Machines {
		ref := e.Ref().String()
		if e.V.Cost == 0 || slices.ContainsFunc(f.Nodes, func(n finance.NodeCost) bool { return n.Inventory == ref || strings.EqualFold(n.Name, e.V.Name) }) {
			continue
		}
		out.Nodes = append(out.Nodes, finance.NodeCost{Name: e.V.Name, Inventory: ref, Panel: e.V.Provider, Rent: e.V.Cost, Since: e.V.Since})
	}
	return &out
}

// --- writing ----------------------------------------------------------------

func newID() string {
	b := make([]byte, 6)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// clean trims the texts and refuses the ones no form can send.
func clean(long int, texts ...*string) error {
	for _, t := range texts {
		*t = strings.TrimSpace(*t)
		if len(*t) > long {
			return ErrTooLong
		}
	}
	return nil
}

func (m *Manager) saveEntry(ctx context.Context, prefix, id string, v any, version int, by string) (string, error) {
	if id == "" {
		id, version = newID(), 0
	} else if version == 0 {
		return "", store.ErrSettingChanged
	}
	return id, m.save(ctx, prefix+id, v, nil, version, by)
}

// SaveCustomer adds (id "") or changes a customer, and returns its id.
func (m *Manager) SaveCustomer(ctx context.Context, id string, c ManualCustomer, version int, by string) (string, error) {
	if err := clean(200, &c.Name, &c.Email); err != nil {
		return "", err
	}
	if c.Name == "" {
		return "", ErrNoName
	}
	if c.Email != "" {
		if a, err := mail.ParseAddress(c.Email); err != nil || a.Address != c.Email {
			return "", ErrEmail
		}
	}
	return m.saveEntry(ctx, customerPrefix, id, c, version, by)
}

func (m *Manager) SaveMachine(ctx context.Context, id string, x ManualMachine, version int, by string) (string, error) {
	if err := clean(200, &x.Name, &x.Provider, &x.Address, &x.Customer, &x.Backups); err != nil {
		return "", err
	}
	if err := clean(2000, &x.Note); err != nil {
		return "", err
	}
	switch {
	case x.Name == "":
		return "", ErrNoName
	case !slices.Contains(MachineTypes, x.Type):
		return "", ErrMachine
	case x.Cost < 0:
		return "", ErrCost
	case x.Cost > 0 && x.Since.IsZero():
		return "", ErrCostSince
	case slices.ContainsFunc(m.State().Machines, func(e Entry[ManualMachine]) bool { return e.ID != id && strings.EqualFold(e.V.Name, x.Name) }):
		return "", ErrSameName // the finance pages tell machines apart by name
	}
	return m.saveEntry(ctx, machinePrefix, id, x, version, by)
}

func (m *Manager) SaveService(ctx context.Context, id string, x ManualService, version int, by string) (string, error) {
	if err := clean(200, &x.Name, &x.Product, &x.Customer, &x.Host); err != nil {
		return "", err
	}
	if err := clean(2000, &x.Note); err != nil {
		return "", err
	}
	switch {
	case x.Name == "":
		return "", ErrNoName
	case !slices.Contains(serviceStatuses, x.Status):
		return "", ErrStatus
	}
	return m.saveEntry(ctx, servicePrefix, id, x, version, by)
}

// A customer or a machine still in use is kept: its services would lose it.

func (m *Manager) RemoveCustomer(ctx context.Context, id string) error {
	st, ref := m.State(), core.ManualRef(id).String()
	if slices.ContainsFunc(st.Services, func(e Entry[ManualService]) bool { return e.V.Customer == ref }) ||
		slices.ContainsFunc(st.Machines, func(e Entry[ManualMachine]) bool { return e.V.Customer == ref }) {
		return ErrCustomer
	}
	return m.Remove(ctx, customerPrefix+id)
}

func (m *Manager) RemoveMachine(ctx context.Context, id string) error {
	ref := core.ManualRef(id).String()
	if slices.ContainsFunc(m.State().Services, func(e Entry[ManualService]) bool { return e.V.Host == ref }) {
		return ErrMachineUse
	}
	return m.Remove(ctx, machinePrefix+id)
}

func (m *Manager) RemoveService(ctx context.Context, id string) error {
	return m.Remove(ctx, servicePrefix+id)
}

// SaveLink links a service of a billing system to a server, by hand; ""
// gives the choice back to Cairn. The caller checked both references.
func (m *Manager) SaveLink(ctx context.Context, service, server, by string) error {
	return m.saveText(ctx, LinkKey(service), server, by)
}

// SaveOwn says that nobody pays for a server; nil forgets it. The caller
// checked the references.
func (m *Manager) SaveOwn(ctx context.Context, server string, o *core.OwnUse, by string) error {
	if o == nil {
		return m.saveValue(ctx, ownPrefix+server, nil, by)
	}
	if o.Use != core.UseInternal && o.Use != core.UseTest {
		return ErrOwnUse
	}
	if err := clean(500, &o.Note); err != nil {
		return err
	}
	return m.saveValue(ctx, ownPrefix+server, o, by)
}

// SaveTicketLink ties a ticket contact (core.Ticket.LinkKey) to a customer;
// "" unties it. The caller checked both.
func (m *Manager) SaveTicketLink(ctx context.Context, key, customer, by string) error {
	return m.saveText(ctx, ticketPrefix+key, customer, by)
}

// saveText sets a one-text setting whatever its version, or removes it.
func (m *Manager) saveText(ctx context.Context, key, text, by string) error {
	if text == "" {
		return m.saveValue(ctx, key, nil, by)
	}
	return m.saveValue(ctx, key, text, by)
}

// saveValue sets a setting whatever its version; nil removes it.
func (m *Manager) saveValue(ctx context.Context, key string, value any, by string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	version := 0
	list, err := m.Store.Settings(ctx)
	if err != nil {
		return err
	}
	for _, v := range list {
		if v.Key == key {
			version = v.Version
		}
	}
	switch {
	case value != nil:
		err = m.put(ctx, key, value, nil, version, by)
	case version > 0:
		err = m.Store.DeleteSetting(ctx, key)
	}
	if err != nil {
		return err
	}
	return m.reload(ctx)
}
