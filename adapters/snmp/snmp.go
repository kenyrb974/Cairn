// Package snmp reads what has no agent and no API: UPS, power strips,
// switches, storage boxes. Read-only, with SNMP v2c, or v3 with a signed and
// encrypted session. It only knows public tables (HOST-RESOURCES, IF, UPS)
// and the power ones of APC.
package snmp

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/big"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gosnmp/gosnmp"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/gear"
)

type Options struct {
	Name, Hosts string // Hosts: see gear.Parse
	// User is empty for v2c, where Password is the community. With v3,
	// Password signs and Privacy encrypts (empty: the same one).
	User, Password, Privacy string
}

func New(o Options) (*gear.Source, error) {
	r := &reader{o: o, way: map[string]int{}}
	return gear.New(o.Name, "snmp", o.Hosts, r.read)
}

type reader struct {
	o Options

	mu  sync.Mutex
	way map[string]int // of ways, the one a device accepted
}

// ways are the algorithms of v3, tried in order. MD5 and DES are left out:
// they no longer protect anything.
var ways = []struct {
	auth gosnmp.SnmpV3AuthProtocol
	priv gosnmp.SnmpV3PrivProtocol
}{{gosnmp.SHA256, gosnmp.AES}, {gosnmp.SHA, gosnmp.AES}, {gosnmp.SHA256, gosnmp.AES256}, {gosnmp.SHA512, gosnmp.AES256}}

func (r *reader) read(ctx context.Context, d gear.Device) (core.Usage, string, error) {
	u, err := r.usage(ctx, d)
	return u, "", err
}

func (r *reader) usage(ctx context.Context, d gear.Device) (core.Usage, error) {
	at, err := d.Lookup(ctx, 161)
	if err != nil {
		return core.Usage{}, err
	}
	open := func(way int) (*gosnmp.GoSNMP, error) {
		c := &gosnmp.GoSNMP{Target: at.Addr().String(), Port: at.Port(), Transport: "udp", Context: ctx, Timeout: 3 * time.Second, Retries: 2,
			MaxOids: 20, MaxRepetitions: 20, Version: gosnmp.Version2c, Community: r.o.Password}
		if r.o.User != "" {
			c.Version, c.Community = gosnmp.Version3, ""
			c.SecurityModel, c.MsgFlags = gosnmp.UserSecurityModel, gosnmp.AuthPriv
			c.SecurityParameters = &gosnmp.UsmSecurityParameters{UserName: r.o.User,
				AuthenticationProtocol: ways[way].auth, AuthenticationPassphrase: r.o.Password,
				PrivacyProtocol: ways[way].priv, PrivacyPassphrase: cmp.Or(r.o.Privacy, r.o.Password)}
		}
		if err := c.Connect(); err != nil {
			return nil, err
		}
		if _, err := c.Get([]string{sysName}); err != nil {
			c.Conn.Close()
			return nil, err
		}
		return c, nil
	}
	r.mu.Lock()
	first := r.way[d.Host]
	r.mu.Unlock()
	order := []int{first}
	for i := range ways {
		if i != first && r.o.User != "" {
			order = append(order, i)
		}
	}
	for _, way := range order {
		var c *gosnmp.GoSNMP
		if c, err = open(way); err == nil {
			defer c.Conn.Close()
			r.mu.Lock()
			r.way[d.Host] = way
			r.mu.Unlock()
			u, err := ask(c)
			return u, explain(err)
		}
		if silent(err) {
			break // the algorithms have nothing to do with it
		}
	}
	if r.o.User != "" && !silent(err) { // each version of gosnmp words it its own way
		err = fmt.Errorf("%w: %w", gear.ErrDenied, err)
	}
	return core.Usage{}, explain(err)
}

func silent(err error) bool {
	return errors.Is(err, gosnmp.ErrMaxRetriesExceeded) || errors.Is(err, context.DeadlineExceeded)
}

func explain(err error) error {
	if err != nil && silent(err) {
		return fmt.Errorf("%w: %w", gear.ErrSilent, err)
	}
	return err
}

// session is what is asked of gosnmp.
type session interface {
	Get(oids []string) (*gosnmp.SnmpPacket, error)
	BulkWalkAll(root string) ([]gosnmp.SnmpPDU, error)
}

const (
	sysName = ".1.3.6.1.2.1.1.5.0"

	// HOST-RESOURCES-MIB
	hrProcessorLoad = ".1.3.6.1.2.1.25.3.3.1.2"
	hrStorageType   = ".1.3.6.1.2.1.25.2.3.1.2"
	hrStorageDescr  = ".1.3.6.1.2.1.25.2.3.1.3"
	hrStorageUnits  = ".1.3.6.1.2.1.25.2.3.1.4"
	hrStorageSize   = ".1.3.6.1.2.1.25.2.3.1.5"
	hrStorageUsed   = ".1.3.6.1.2.1.25.2.3.1.6"
	storageRAM      = ".1.3.6.1.2.1.25.2.1.2"
	storageDisk     = ".1.3.6.1.2.1.25.2.1.4"

	// IF-MIB
	ifType             = ".1.3.6.1.2.1.2.2.1.3"
	ifHCInOctets       = ".1.3.6.1.2.1.31.1.1.1.6"
	ifHCOutOctets      = ".1.3.6.1.2.1.31.1.1.1.10"
	ifConnectorPresent = ".1.3.6.1.2.1.31.1.1.1.17"

	// UPS-MIB (RFC 1628)
	upsBatteryStatus = ".1.3.6.1.2.1.33.1.2.1.0"
	upsOutputSource  = ".1.3.6.1.2.1.33.1.4.1.0"
	upsOutputPower   = ".1.3.6.1.2.1.33.1.4.4.1.4" // watts, by phase

	// PowerNet-MIB (APC)
	apcBatteryReplace = ".1.3.6.1.4.1.318.1.1.1.2.2.4.0"
	apcOutputStatus   = ".1.3.6.1.4.1.318.1.1.1.4.1.1.0"
	apcActivePower    = ".1.3.6.1.4.1.318.1.1.1.4.2.8.0"  // watts
	apcStripPower     = ".1.3.6.1.4.1.318.1.1.12.1.16.0"  // watts
	apcStrip2Power    = ".1.3.6.1.4.1.318.1.1.26.4.3.1.5" // hundredths of a kilowatt, by strip
)

func ask(c session) (core.Usage, error) {
	var u core.Usage
	got, err := c.Get([]string{sysName, upsBatteryStatus, upsOutputSource, apcBatteryReplace, apcOutputStatus, apcActivePower, apcStripPower})
	if err != nil {
		return u, err
	}
	one := map[string]float64{}
	for _, v := range got.Variables {
		if v.Name == sysName {
			u.Name = text(v)
		} else if n, ok := number(v); ok {
			one[v.Name] = n
		}
	}
	walk := func(root string) map[string]gosnmp.SnmpPDU {
		if err != nil {
			return nil
		}
		var list []gosnmp.SnmpPDU
		list, err = c.BulkWalkAll(root)
		out := map[string]gosnmp.SnmpPDU{}
		for _, v := range list {
			out[strings.TrimPrefix(v.Name, root+".")] = v
		}
		return out
	}

	// Power: a device answers to one of these at most, or says it twice.
	sum := func(rows map[string]gosnmp.SnmpPDU, unit float64) float64 {
		total := 0.0
		for _, v := range rows {
			if n, ok := number(v); ok && n > 0 { // -1: not measured
				total += n * unit
			}
		}
		return total
	}
	watts := sum(walk(apcStrip2Power), 10)
	phases := walk(upsOutputPower)
	watts = cmp.Or(watts, max(one[apcStripPower], 0), max(one[apcActivePower], 0), sum(phases, 1))
	if watts > 0 {
		u.Power = &watts
	}

	battery, isUPS := one[upsBatteryStatus]
	source, hasSource := one[upsOutputSource]
	replace, hasReplace := one[apcBatteryReplace]
	apc, hasAPC := one[apcOutputStatus]
	if isUPS || hasSource || hasReplace || hasAPC {
		u.Checked = true
		if battery == 3 || battery == 4 || replace == 2 { // low, depleted; to be replaced
			u.Faults = append(u.Faults, core.Fault{Kind: core.FaultBattery})
		}
		if source == 5 || apc == 3 {
			u.Faults = append(u.Faults, core.Fault{Kind: core.FaultOutage})
		}
	}

	load, n := 0.0, 0
	for _, v := range walk(hrProcessorLoad) {
		if x, ok := number(v); ok {
			load += x
			n++
		}
	}
	if n > 0 {
		load /= float64(n) * 100
		u.CPU = &load
	}
	storage(&u, walk(hrStorageType), walk(hrStorageDescr), walk(hrStorageUnits), walk(hrStorageSize), walk(hrStorageUsed))

	kinds, real := walk(ifType), walk(ifConnectorPresent)
	traffic := func(rows map[string]gosnmp.SnmpPDU) *int64 {
		total, found := 0.0, false
		for id, v := range rows {
			kind, _ := number(kinds[id])
			plug, _ := number(real[id])
			// Ethernet with a socket: bridges, tunnels and VLANs repeat it.
			if x, ok := number(v); ok && kind == 6 && plug == 1 {
				total, found = total+x, true
			}
		}
		if !found || total > math.MaxInt64/2 {
			return nil
		}
		t := int64(total)
		return &t
	}
	u.NetInTotal, u.NetOutTotal = traffic(walk(ifHCInOctets)), traffic(walk(ifHCOutOctets))
	if u.MemTotal == 0 || u.Checked || u.Power != nil {
		u.Kind = core.UsageDevice
	}
	return u, err
}

// storage fills the memory and the disk of the system: "/", or C: on
// Windows, or the largest when neither exists.
func storage(u *core.Usage, types, names, units, sizes, used map[string]gosnmp.SnmpPDU) {
	cache := 0.0
	largest := false
	for _, id := range slices.Sorted(maps.Keys(types)) {
		unit, ok1 := number(units[id])
		size, ok2 := number(sizes[id])
		full, ok3 := number(used[id])
		if !ok1 || !ok2 || !ok3 || unit <= 0 || size <= 0 || full < 0 { // negative: too large for the table
			continue
		}
		size, full = size*unit, full*unit
		name := text(names[id])
		switch oid, _ := types[id].Value.(string); oid {
		case storageRAM:
			if u.MemTotal == 0 && full <= size {
				u.MemUsed, u.MemTotal = int64(full), int64(size)
			}
		case storageDisk:
			system := name == "/" || strings.HasPrefix(strings.ToUpper(name), "C:")
			if system || u.DiskTotal == 0 || largest && int64(size) > u.DiskTotal {
				if u.DiskTotal == 0 || largest {
					u.DiskUsed, u.DiskTotal, largest = int64(full), int64(size), !system
				}
			}
		default: // Linux counts these as used memory
			if name == "Cached memory" || name == "Memory buffers" {
				cache += full
			}
		}
	}
	if left := u.MemUsed - int64(cache); left > 0 {
		u.MemUsed = left
	}
}

func number(v gosnmp.SnmpPDU) (float64, bool) {
	switch v.Type {
	case gosnmp.Integer, gosnmp.Counter32, gosnmp.Gauge32, gosnmp.Uinteger32, gosnmp.Counter64:
		f, _ := new(big.Float).SetInt(gosnmp.ToBigInt(v.Value)).Float64()
		return f, true
	}
	return 0, false
}

func text(v gosnmp.SnmpPDU) string {
	b, _ := v.Value.([]byte)
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || r == '\uFFFD' {
			return -1
		}
		return r
	}, strings.ToValidUTF8(string(b[:min(len(b), 200)]), "")))
}
