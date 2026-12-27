package snmp

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/gosnmp/gosnmp"

	"github.com/kenyrb974/cairn/internal/core"
)

// tree answers like a device: values by OID.
type tree map[string]any

func pdu(oid string, v any) gosnmp.SnmpPDU {
	p := gosnmp.SnmpPDU{Name: oid, Value: v, Type: gosnmp.Integer}
	switch x := v.(type) {
	case string:
		if strings.HasPrefix(x, ".1.") {
			p.Type = gosnmp.ObjectIdentifier
			break
		}
		p.Type, p.Value = gosnmp.OctetString, []byte(x)
	case uint64:
		p.Type = gosnmp.Counter64
	case nil:
		p.Type = gosnmp.NoSuchObject
	}
	return p
}

func (tr tree) Get(oids []string) (*gosnmp.SnmpPacket, error) {
	var out gosnmp.SnmpPacket
	for _, o := range oids {
		out.Variables = append(out.Variables, pdu(o, tr[o]))
	}
	return &out, nil
}

func (tr tree) BulkWalkAll(root string) ([]gosnmp.SnmpPDU, error) {
	if tr["broken"] == root {
		return nil, errors.New("cut")
	}
	var out []gosnmp.SnmpPDU
	for o, v := range tr {
		if strings.HasPrefix(o, root+".") {
			out = append(out, pdu(o, v))
		}
	}
	return out, nil
}

func TestPower(t *testing.T) {
	for name, c := range map[string]struct {
		tree   tree
		watts  float64
		faults []core.Fault
	}{
		"UPS of RFC 1628, three phases, on battery": {tree{upsBatteryStatus: 3, upsOutputSource: 5, upsOutputPower + ".1": 100, upsOutputPower + ".2": 150, upsOutputPower + ".3": 50}, 300,
			[]core.Fault{{Kind: core.FaultBattery}, {Kind: core.FaultOutage}}},
		"APC UPS":                    {tree{apcActivePower: 412, apcOutputStatus: 2, apcBatteryReplace: 1, upsOutputPower + ".1": 410}, 412, nil},
		"APC UPS, worn battery":      {tree{apcOutputStatus: 3, apcBatteryReplace: 2}, 0, []core.Fault{{Kind: core.FaultBattery}, {Kind: core.FaultOutage}}},
		"APC strip":                  {tree{apcStripPower: 850}, 850, nil},
		"recent APC strips, chained": {tree{apcStrip2Power + ".1": 85, apcStrip2Power + ".2": 15, apcStripPower: 850}, 1000, nil},
		"APC strip without a meter":  {tree{apcStrip2Power + ".1": -1}, 0, nil},
	} {
		u, err := ask(c.tree)
		if err != nil || u.Kind != core.UsageDevice || !slices.Equal(u.Faults, c.faults) || (u.Power == nil) != (c.watts == 0) || u.Power != nil && *u.Power != c.watts {
			t.Errorf("%s: %+v %v", name, u, err)
		}
	}
}

func TestSystem(t *testing.T) {
	const gib = 1 << 30
	nas := tree{sysName: "nas1\x00", hrProcessorLoad + ".1": 20, hrProcessorLoad + ".2": 40}
	for id, row := range map[string][]any{
		".1":  {storageRAM, "Physical memory", 1024, 8 * gib / 1024, 6 * gib / 1024},
		".6":  {".1.3.6.1.2.1.25.2.1.1", "Memory buffers", 1024, 8 * gib / 1024, 1 * gib / 1024},
		".7":  {".1.3.6.1.2.1.25.2.1.1", "Cached memory", 1024, 8 * gib / 1024, 2 * gib / 1024},
		".31": {storageDisk, "/boot", 4096, gib / 4096, 0},
		".36": {storageDisk, "/", 4096, 100 * gib / 4096, 25 * gib / 4096},
		".40": {storageDisk, "/data", 4096, 900 * gib / 4096, gib / 4096},
		".41": {storageDisk, "/huge", 4096, -5, 1}, // too large for the table
	} {
		for i, oid := range []string{hrStorageType, hrStorageDescr, hrStorageUnits, hrStorageSize, hrStorageUsed} {
			nas[oid+id] = row[i]
		}
	}
	for id, row := range map[string][3]int{".1": {24, 2, 1000}, ".2": {6, 1, 500}, ".3": {6, 1, 70}, ".4": {6, 2, 9999}} { // loopback, two ports, a bridge
		nas[ifType+id], nas[ifConnectorPresent+id], nas[ifHCInOctets+id], nas[ifHCOutOctets+id] = row[0], row[1], uint64(row[2]), uint64(row[2]*2)
	}
	u, err := ask(nas)
	if err != nil || u.Name != "nas1" || u.Kind != "" || u.Checked || u.Power != nil || u.CPU == nil || *u.CPU < 0.299 || *u.CPU > 0.301 {
		t.Errorf("%+v %v", u, err)
	}
	if u.MemTotal != 8*gib || u.MemUsed != 3*gib || u.DiskTotal != 100*gib || u.DiskUsed != 25*gib {
		t.Errorf("memory %d/%d, disk %d/%d", u.MemUsed, u.MemTotal, u.DiskUsed, u.DiskTotal)
	}
	if u.NetInTotal == nil || *u.NetInTotal != 570 || *u.NetOutTotal != 1140 {
		t.Errorf("traffic %v %v", u.NetInTotal, u.NetOutTotal)
	}
	nas["broken"] = ifHCInOctets // half an answer is no answer
	if _, err := ask(nas); err == nil {
		t.Error("cut answer accepted")
	}
}
