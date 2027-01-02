package snmp

import (
	"errors"
	"fmt"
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
		// The values of these come from records of real devices.
		"Raritan":               {tree{sysObjectID: ".1.3.6.1.4.1.13742.6", ".1.3.6.1.4.1.13742.6.5.2.3.1.4.1.1.1": 7, ".1.3.6.1.4.1.13742.6.5.2.3.1.4.1.1.5": 1665, ".1.3.6.1.4.1.13742.6.5.2.3.1.4.1.1.6": 1700}, 1665, nil},
		"Eaton strips, chained": {tree{sysObjectID: ".1.3.6.1.4.1.534.6.6.7", ".1.3.6.1.4.1.534.6.6.7.3.4.1.4.0.1.1": 334, ".1.3.6.1.4.1.534.6.6.7.3.4.1.4.1.1.1": 581}, 915, nil},
		"Eaton UPS, on battery": {tree{sysObjectID: ".1.3.6.1.4.1.534.1", ".1.3.6.1.4.1.534.1.4.4.1.4.1": 231, ".1.3.6.1.4.1.534.1.4.4.1.4.2": 944, eatonOutputSource: 5}, 1175,
			[]core.Fault{{Kind: core.FaultOutage}}},
		"HPE":                       {tree{sysObjectID: ".1.3.6.1.4.1.232.165.7", ".1.3.6.1.4.1.232.165.7.2.1.1.5.0": 97, ".1.3.6.1.4.1.232.165.2.3.1.1.4.1": 5}, 97, nil},
		"Server Technology":         {tree{sysObjectID: ".1.3.6.1.4.1.1718.4", ".1.3.6.1.4.1.1718.4.1.3.3.1.3.1.1": 1701, ".1.3.6.1.4.1.1718.4.1.3.3.1.3.2.1": 1265}, 2966, nil},
		"Dell, hundredths of a kW":  {tree{sysObjectID: ".1.3.6.1.4.1.674.10903.200.3.1", ".1.3.6.1.4.1.674.10903.200.2.200.110.2.1.3.1": 379}, 3790, nil},
		"APC strip without a meter": {tree{apcStrip2Power + ".1": -1}, 0, nil},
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

func TestStorageBox(t *testing.T) {
	const gib = 1 << 30
	disks := func(tr tree, rows map[string][2]int) tree { // GiB used, in all
		tr[hrStorageType+".1"], tr[hrStorageDescr+".1"], tr[hrStorageUnits+".1"], tr[hrStorageSize+".1"], tr[hrStorageUsed+".1"] = storageRAM, "Physical memory", 1024, 1<<20, 1<<19
		i := 30
		for name, v := range rows {
			i++
			id := fmt.Sprint(".", i)
			tr[hrStorageType+id], tr[hrStorageDescr+id], tr[hrStorageUnits+id], tr[hrStorageUsed+id], tr[hrStorageSize+id] = storageDisk, name, gib, v[0], v[1]
		}
		return tr
	}
	syno := func(system, power, disk, raid int) tree {
		return disks(tree{sysObjectID: ".1.3.6.1.4.1.8072.3.2.10", synoSystem: system, synoPower: power, synoFan: 1, synoCPUFan: 1,
			synoDiskName + ".0": "Disk 1", synoDiskStatus + ".0": 1, synoDiskTemp + ".0": 42,
			synoDiskName + ".1": "Disk 2", synoDiskStatus + ".1": disk, synoDiskTemp + ".1": 38,
			synoRaidName + ".0": "Volume 1", synoRaidStatus + ".0": raid,
		}, map[string][2]int{"/": {1, 2}, "/volume1": {600, 1000}, "/volume2": {100, 4000}, "/volume1/@docker": {9, 9}})
	}
	qnap := func(status int, smart string) tree {
		return disks(tree{sysObjectID: ".1.3.6.1.4.1.24681", qnapDiskName + ".1": "HDD1", qnapDiskStatus + ".1": status, qnapDiskSmart + ".1": smart, qnapDiskTemp + ".1": "30 C/86 F",
			qnapDiskName + ".2": "HDD2", qnapDiskStatus + ".2": -5, qnapDiskSmart + ".2": "--", qnapDiskTemp + ".2": "--"},
			map[string][2]int{"/mnt/HDA_ROOT": {1, 2}, "/share/CACHEDEV1_DATA": {600, 1000}, "/share/CACHEDEV2_DATA": {1, 4000}})
	}
	for name, c := range map[string]struct {
		tree   tree
		temp   float64
		faults []core.Fault
	}{
		"Synology":                       {syno(1, 1, 1, 1), 42, nil},
		"Synology, new disk, repairing":  {syno(1, 1, 3, 2), 42, nil},
		"Synology, crashed disk":         {syno(1, 1, 5, 11), 42, []core.Fault{{Kind: core.FaultDisk, Part: "Disk 2"}, {Kind: core.FaultDisk, Part: "Volume 1"}}},
		"Synology, power supply":         {syno(1, 2, 1, 1), 42, []core.Fault{{Kind: core.FaultPower}}},
		"Synology that does not say why": {syno(2, 1, 1, 1), 42, []core.Fault{{Kind: core.FaultHardware}}},
		"QNAP":                           {qnap(0, "GOOD"), 30, nil},
		"QNAP, SMART":                    {qnap(0, "Abnormal"), 30, []core.Fault{{Kind: core.FaultDisk, Part: "HDD1"}}},
		"QNAP, errors":                   {qnap(-9, "GOOD"), 30, []core.Fault{{Kind: core.FaultDisk, Part: "HDD1"}}},
	} {
		u, err := ask(c.tree)
		if err != nil || u.Kind != "" || !u.Checked || !slices.Equal(u.Faults, c.faults) || u.DiskTemp == nil || *u.DiskTemp != c.temp {
			t.Errorf("%s: %+v %v", name, u, err)
		}
		if u.DiskUsed != 600*gib || u.DiskTotal != 1000*gib {
			t.Errorf("%s: disk %d/%d GiB, want the fullest volume", name, u.DiskUsed/gib, u.DiskTotal/gib)
		}
	}
}
