package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// machine writes a fake /proc and /sys.
func machine(t *testing.T, files map[string]string) *Reader {
	t.Helper()
	root := t.TempDir()
	r := &Reader{Version: "v1", root: root, now: time.Now, statfs: func(string) (int64, int64, error) { return 0, 0, errors.New("none") }}
	r.write(t, files)
	return r
}

func (r *Reader) write(t *testing.T, files map[string]string) {
	t.Helper()
	for name, text := range files {
		p := filepath.Join(r.root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const netDev = `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
    lo: 900 0 0 0 0 0 0 0 900 0 0 0 0 0 0 0
  eth0: %IN 0 0 0 0 0 0 0 %OUT 0 0 0 0 0 0 0
 vmbr0: 5000 0 0 0 0 0 0 0 5000 0 0 0 0 0 0 0
`

func TestReadLoad(t *testing.T) {
	r := machine(t, map[string]string{
		"proc/sys/kernel/hostname":      "nas\n",
		"proc/uptime":                   "86400.55 1000.0\n",
		"etc/os-release":                "NAME=x\nPRETTY_NAME=\"Debian GNU/Linux 13\"\n",
		"proc/meminfo":                  "MemTotal: 1000 kB\nMemFree: 10 kB\nMemAvailable: 400 kB\n",
		"sys/class/net/eth0/device/x":   "",
		"sys/class/net/vmbr0/address":   "",
		"proc/stat":                     "cpu  100 0 100 800 0 0 0 0 50 0\ncpu0 1 1 1 1\n",
		"proc/net/dev":                  strings.NewReplacer("%IN", "1000", "%OUT", "2000").Replace(netDev),
		"sys/class/hwmon/hwmon0/unused": "",
	})
	now := time.Unix(1e9, 0)
	r.now = func() time.Time { return now }
	first := r.Read()
	if first.Host != "nas" || first.OS != "Debian GNU/Linux 13" || first.Uptime != 86400 || first.MemUsed != 600*1024 || first.MemTotal != 1000*1024 {
		t.Errorf("%+v", first)
	}
	if first.CPU != nil || first.NetIn != nil {
		t.Error("a rate from one reading")
	}
	now = now.Add(time.Minute)
	r.write(t, map[string]string{ // 25 busy of 100, 60 waiting for a disk
		"proc/stat":    "cpu  120 0 105 815 60 0 0 0 60 0\n",
		"proc/net/dev": strings.NewReplacer("%IN", "61000", "%OUT", "2600").Replace(netDev),
	})
	got := r.Read()
	if got.CPU == nil || *got.CPU != 0.25 || got.NetIn == nil || *got.NetIn != 1000 || *got.NetOut != 10 {
		t.Errorf("cpu %v net %v %v", got.CPU, got.NetIn, got.NetOut)
	}
	// Averaged over the last five minutes, not since the start.
	for range 20 {
		now = now.Add(time.Minute)
		r.Read()
	}
	if len(r.past) > 6 || *r.Read().NetIn != 0 {
		t.Errorf("window: %d readings", len(r.past))
	}
	// A card that starts again from zero gives no rate.
	r.write(t, map[string]string{"proc/net/dev": strings.NewReplacer("%IN", "5", "%OUT", "5").Replace(netDev)})
	now = now.Add(time.Minute)
	if got := r.Read(); got.NetIn != nil {
		t.Errorf("counter back to zero: %v", *got.NetIn)
	}
	now = now.Add(time.Minute)
	if got := r.Read(); got.NetIn == nil || *got.NetIn != 0 {
		t.Error("no rate after the card started again")
	}
}

func TestReadDisks(t *testing.T) {
	const g = 1 << 30
	r := machine(t, map[string]string{"etc/hosts": "", "proc/self/mounts": `/dev/sda2 / ext4 rw 0 0
/dev/sdz /etc/hosts ext4 rw 0 0
/dev/sda1 /boot/efi vfat rw 0 0
tmpfs /run tmpfs rw 0 0
/dev/sdb1 /mnt/my\040data xfs rw 0 0
/dev/sdb1 /srv/bound/deeper/place xfs rw 0 0
nas:/export /mnt/nfs nfs4 rw 0 0
/dev/loop0 /snap/x squashfs ro 0 0
tank /tank zfs rw 0 0
tank/vm /tank/vm zfs rw 0 0
/dev/sdc1 /home/secret ext4 rw 0 0
`})
	asked := []string{}
	r.statfs = func(p string) (int64, int64, error) {
		asked = append(asked, p)
		switch p {
		case "/":
			return 10 * g, 30 * g, nil
		case "/etc/hosts":
			return 10 * g, 30 * g, nil
		case "/boot/efi":
			return 1 << 20, 1 << 28, nil
		case "/mnt/my data":
			return 900 * g, 100 * g, nil
		case "/tank":
			return 1 * g, 500 * g, nil
		case "/tank/vm":
			return 299 * g, 500 * g, nil
		}
		return 0, 0, os.ErrPermission
	}
	want := []Disk{{"/", 10 * g, 40 * g}, {"/mnt/my data", 900 * g, 1000 * g}, {"/tank", 300 * g, 800 * g}}
	if got := r.disksInTime(time.Minute); !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
	if slices.Contains(asked, "/mnt/nfs") {
		t.Error("asked a network disk, which can block")
	}
	// A disk that hangs delays nothing, and is not asked again meanwhile.
	release, calls := make(chan bool), 0
	r.statfs = func(string) (int64, int64, error) { calls++; <-release; return 0, 0, os.ErrInvalid }
	for range 3 {
		if got := r.disksInTime(time.Millisecond); got != nil {
			t.Error("answer of a hung disk")
		}
	}
	close(release)
	<-r.disks
	if calls < 1 {
		t.Error("never asked")
	}
}

func TestMemoryOfZFS(t *testing.T) {
	files := map[string]string{"proc/meminfo": "MemTotal: 64000000 kB\nMemAvailable: 24000000 kB\n",
		"proc/spl/kstat/zfs/arcstats": "6 1 0x01 91 4368 5266997922 97951858082072\nname type data\nsize 4 32768000000\nc_min 4 2048000000\nc_max 4 32768000000\n"}
	r := machine(t, files)
	if used, total := r.memory(); used != (40000000-30000000)*1024 || total != 64000000*1024 {
		t.Errorf("%d of %d", used, total)
	}
	r.write(t, map[string]string{"proc/spl/kstat/zfs/arcstats": "size 4 1000\nc_min 4 2000\n"})
	if used, _ := r.memory(); used != 40000000*1024 {
		t.Errorf("a cache at its smallest: %d", used)
	}
}

func TestManyCores(t *testing.T) {
	files := map[string]string{"sys/class/hwmon/hwmon2/name": "nvme\n", "sys/class/hwmon/hwmon2/temp1_input": "40000\n"}
	for chip := range 2 {
		dir := fmt.Sprintf("sys/class/hwmon/hwmon%d/", chip)
		files[dir+"name"] = "coretemp\n"
		files[dir+"temp1_input"], files[dir+"temp1_label"] = fmt.Sprintf("%d000\n", 60+chip), fmt.Sprintf("Package id %d\n", chip)
		for core := range 40 {
			files[fmt.Sprintf("%stemp%d_input", dir, core+2)] = "50000\n"
			files[fmt.Sprintf("%stemp%d_label", dir, core+2)] = fmt.Sprintf("Core %d\n", core)
		}
	}
	rep := machine(t, files).Read()
	if hot := rep.Hottest(SensorCPU); len(rep.Sensors) != 3 || hot == nil || *hot != 61 || rep.Hottest(SensorDisk) == nil {
		t.Errorf("%+v", rep.Sensors)
	}
}

func TestReadSensors(t *testing.T) {
	r := machine(t, map[string]string{
		"sys/class/hwmon/hwmon0/name":               "k10temp\n",
		"sys/class/hwmon/hwmon0/temp1_input":        "75000\n",
		"sys/class/hwmon/hwmon0/temp1_label":        "Tctl\n",
		"sys/class/hwmon/hwmon0/temp2_input":        "65250\n",
		"sys/class/hwmon/hwmon0/temp2_label":        "Tdie\n",
		"sys/class/hwmon/hwmon1/name":               "drivetemp\n",
		"sys/class/hwmon/hwmon1/temp1_input":        "41000\n",
		"sys/class/hwmon/hwmon1/device/block/sda/x": "",
		"sys/class/hwmon/hwmon2/name":               "nvme\n",
		"sys/class/hwmon/hwmon2/temp1_input":        "52850\n",
		"sys/class/hwmon/hwmon2/temp1_label":        "Composite\n",
		"sys/class/hwmon/hwmon2/temp2_input":        "80000\n",
		"sys/class/hwmon/hwmon2/temp2_label":        "Sensor 2\n",
		"sys/class/hwmon/hwmon3/name":               "nct6775\n",
		"sys/class/hwmon/hwmon3/temp1_input":        "-128000\n", // not wired
		"sys/class/hwmon/hwmon3/temp2_input":        "33000\n",
		"sys/class/hwmon/hwmon3/temp3_input":        "oops\n",
		"sys/class/thermal/thermal_zone0/type":      "x86_pkg_temp\n",
		"sys/class/thermal/thermal_zone0/temp":      "99000\n", // already said by hwmon
	})
	if err := os.Symlink("../../nvme/nvme0", filepath.Join(r.root, "sys/class/hwmon/hwmon2/device")); err != nil {
		t.Skip(err)
	}
	want := []Sensor{{SensorCPU, "k10temp Tdie", 65.25}, {SensorDisk, "sda", 41}, {SensorDisk, "nvme0", 52.85}, {SensorOther, "nct6775", 33}}
	got := r.sensors()
	if !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
	rep := Report{Sensors: got}
	if *rep.Hottest(SensorCPU) != 65.25 || *rep.Hottest(SensorDisk) != 52.85 || (Report{}).Hottest(SensorCPU) != nil {
		t.Error("hottest")
	}
	board := machine(t, map[string]string{"sys/class/thermal/thermal_zone0/type": "cpu-thermal", "sys/class/thermal/thermal_zone0/temp": "48312"})
	if got := board.sensors(); len(got) != 1 || got[0] != (Sensor{SensorCPU, "cpu-thermal", 48.312}) {
		t.Errorf("small board: %+v", got)
	}
}

func TestReadPools(t *testing.T) {
	r := machine(t, map[string]string{
		"proc/spl/kstat/zfs/arcstats":         "x",
		"proc/spl/kstat/zfs/rpool/state":      "ONLINE\n",
		"proc/spl/kstat/zfs/tank/state":       "DEGRADED\n",
		"proc/spl/kstat/zfs/old/iostats":      "x", // before ZFS 0.8
		"proc/spl/kstat/zfs/empty/state":      "",
		"proc/spl/kstat/zfs/on its/state":     "SUSPENDED\n",
		"sys/block/md0/md/array_state":        "clean\n",
		"sys/block/md0/md/degraded":           "0\n",
		"sys/block/md1/md/array_state":        "active\n",
		"sys/block/md1/md/degraded":           "1\n",
		"sys/block/md2/md/array_state":        "clean\n", // RAID 0
		"sys/block/md3/md/array_state":        "broken\n",
		"sys/block/md4/md/array_state":        "inactive\n", // too few disks to start
		"sys/block/md4/md/metadata_version":   "1.2\n",
		"sys/block/md5/md/array_state":        "clear\n",
		"sys/block/md126/md/array_state":      "clean\n",
		"sys/block/md126/md/metadata_version": "external:/md127/0\n",
		"sys/block/md127/md/array_state":      "inactive\n", // the container of a RAID of the BIOS
		"sys/block/md127/md/metadata_version": "external:imsm\n",
		"sys/block/sda/size":                  "1",
	})
	want := []Pool{{PoolZFS, "on its", "SUSPENDED"}, {PoolZFS, "rpool", PoolOnline}, {PoolZFS, "tank", PoolDegraded},
		{PoolRAID, "md0", PoolOnline}, {PoolRAID, "md1", PoolDegraded}, {PoolRAID, "md126", PoolOnline}, {PoolRAID, "md2", PoolOnline},
		{PoolRAID, "md3", PoolFaulted}, {PoolRAID, "md4", PoolFaulted}}
	if got := r.Read().Pools; !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
	got := Report{Pools: append(want, Pool{PoolZFS, "tank", PoolOnline}, Pool{PoolZFS, "x", "<b>"}, Pool{"y", "x", PoolOnline}, Pool{PoolRAID, "\n", PoolOnline})}.Clean().Pools
	if !slices.Equal(got, want) {
		t.Errorf("clean: %+v", got)
	}
}

func TestDrives(t *testing.T) {
	r := machine(t, nil)
	now := time.Unix(1e9, 0)
	r.now = func() time.Time { return now }
	path := filepath.Join(r.root, smartFile)
	const sda, nvme = "--json=c -n standby -i -H -A -d sat /dev/sda", "--json=c -n standby -i -H -A -d nvme /dev/nvme0"
	says := map[string]string{
		"--json=c --scan": `{"devices":[{"name":"/dev/sda","type":"sat"},{"name":"/dev/nvme0","type":"nvme"},{"name":"/dev/bus/0","type":"megaraid,3"},{"name":"/dev/sdz","type":"scsi"}]}`,
		sda:               `{"model_name":"OLD","smart_status":{"passed":false}}`,
		nvme:              `{"model_name":"FAST","smart_status":{"passed":true},"nvme_smart_health_information_log":{"percentage_used":93}}`,
		"--json=c -n standby -i -H -A -d megaraid,3 /dev/bus/0": `{"smart_status":{"passed":true},"endurance_used":{"current_percent":4}}`,
	}
	run := func(_ context.Context, args ...string) ([]byte, error) {
		if out, ok := says[strings.Join(args, " ")]; ok {
			return []byte(out), errors.New("exit status 8") // it also tells of old errors that way
		}
		return nil, errors.New("exit status 2")
	}
	check := func(when string) {
		t.Helper()
		if n, err := saveDrives(t.Context(), run, path, now); n != 3 || err != nil {
			t.Fatalf("%s: %d %v", when, n, err)
		}
		d := r.Read().Drives
		if len(d) != 3 || d[0].Name != "sda" || d[0].Model != "OLD" || !d[0].Failing || d[0].Wear != nil || d[1].Failing || *d[1].Wear != 93 || d[2].Name != "bus/0 megaraid,3" || *d[2].Wear != 4 {
			t.Fatalf("%s: %+v", when, d)
		}
	}
	check("first")
	says[sda] = `{"smartctl":{"exit_status":2}}` // asleep: it keeps what it said
	check("asleep")
	now = now.Add(smartFresh + time.Minute)
	if d := r.Read().Drives; d != nil {
		t.Errorf("an old answer is sent: %+v", d)
	}
	delete(says, "--json=c --scan")
	if _, err := saveDrives(t.Context(), run, path, now); err == nil {
		t.Error("no error without smartctl")
	}
	wear := 300
	if got := (Report{Drives: []Drive{{Name: "a\x00", Wear: &wear}, {Name: "a"}, {}}}).Clean().Drives; len(got) != 1 || got[0].Name != "a" || got[0].Wear != nil {
		t.Errorf("clean: %+v", got)
	}
}

// The tables below come from records of real disks.
func TestDriveAttributes(t *testing.T) {
	for name, c := range map[string]struct {
		report     string
		wear       int // -1: not said
		unreadable int64
	}{
		"Intel S3500":   {`"rotation_rate":0,"ata_smart_attributes":{"table":[{"id":197,"name":"Current_Pending_Sector","value":100,"raw":{"value":0}},{"id":232,"name":"Available_Reservd_Space","value":100,"raw":{"value":0}},{"id":233,"name":"Media_Wearout_Indicator","value":15,"raw":{"value":0}}]}`, 85, 0},
		"Micron 5300":   {`"rotation_rate":0,"ata_smart_attributes":{"table":[{"id":173,"name":"Avg_Block-Erase_Count","value":99,"raw":{"value":99}},{"id":202,"name":"Percent_Lifetime_Remain","value":99,"raw":{"value":1}}]}`, 1, 0},
		"Samsung PM863": {`"rotation_rate":0,"ata_smart_attributes":{"table":[{"id":177,"name":"Wear_Leveling_Count","value":90,"raw":{"value":1773}},{"id":202,"name":"Exception_Mode_Status","value":100,"raw":{"value":0}}]}`, 10, 0},
		"Dell S3520":    {`"rotation_rate":0,"ata_smart_attributes":{"table":[{"id":233,"name":"Total_LBAs_Written","value":100,"raw":{"value":129493}}]}`, -1, 0},
		"hard disk":     {`"rotation_rate":5400,"ata_smart_attributes":{"table":[{"id":5,"name":"Reallocated_Sector_Ct","value":100,"raw":{"value":10}},{"id":197,"name":"Current_Pending_Sector","value":100,"raw":{"value":10}},{"id":198,"name":"Offline_Uncorrectable","value":100,"raw":{"value":10}}]}`, -1, 10},
		"SSD, passing":  {`"rotation_rate":0,"ata_smart_attributes":{"table":[{"id":197,"name":"Current_Pending_ECC_Cnt","value":100,"raw":{"value":1}}]}`, -1, 0},
		"SAS SSD":       {`"rotation_rate":0,"scsi_percentage_used_endurance_indicator":12`, 12, 0},
	} {
		run := func(_ context.Context, args ...string) ([]byte, error) {
			if slices.Contains(args, "--scan") {
				return []byte(`{"devices":[{"name":"/dev/sda","type":"sat"}]}`), nil
			}
			return []byte(`{"smart_status":{"passed":true},` + c.report + `}`), nil
		}
		list, err := askDrives(t.Context(), run, nil)
		if err != nil || len(list) != 1 {
			t.Fatalf("%s: %v %v", name, list, err)
		}
		got := -1
		if list[0].Wear != nil {
			got = *list[0].Wear
		}
		if got != c.wear || list[0].Unreadable != c.unreadable || list[0].Failing {
			t.Errorf("%s: wear %d, %d unreadable", name, got, list[0].Unreadable)
		}
	}
}

func TestClean(t *testing.T) {
	v := func(f float64) *float64 { return &f }
	bad := Report{Host: "a\x00\nb" + strings.Repeat("é", 500), Uptime: -4, CPU: v(1.5), MemUsed: 9, MemTotal: 3, NetIn: v(-1), NetOut: v(math.Inf(1)),
		Disks:   []Disk{{"relative", 1, 2}, {"/a", 1, 2}, {"/a", 1, 2}, {"/b", 3, 2}, {"/c", -1, 2}},
		Sensors: []Sensor{{"evil", "x", 20}, {SensorCPU, "", 20}, {SensorCPU, "hot", 9000}, {SensorCPU, "nan", math.NaN()}}}
	for i := range 500 {
		bad.Disks = append(bad.Disks, Disk{"/d" + strings.Repeat("x", i%100), 1, 2})
		bad.Sensors = append(bad.Sensors, Sensor{SensorDisk, "d", 30})
	}
	got := bad.Clean()
	if !strings.HasPrefix(got.Host, "ab") || len([]rune(got.Host)) != maxText || got.Uptime != 0 || got.CPU != nil || got.MemTotal != 0 || got.NetIn != nil || got.NetOut != nil {
		t.Errorf("%+v", got)
	}
	if len(got.Disks) != maxDisks || got.Disks[0].Mount != "/a" || got.Disks[1].Mount == "/a" || len(got.Sensors) != maxSensors || got.Sensors[0].Kind != SensorOther {
		t.Errorf("%d disks, %d sensors", len(got.Disks), len(got.Sensors))
	}
}

func TestSender(t *testing.T) {
	for _, bad := range []string{"", "cairn.example.com", "http://cairn.example.com", "http://10.0.0.1:8080", "ftp://x", "https://user:pw@x", "https://x?a=b"} {
		if _, err := NewSender(bad, "t", "", "v1"); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := NewSender("https://x", " \n", "", "v1"); err == nil {
		t.Error("no token accepted")
	}
	status := http.StatusNoContent
	var got Report
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cairn"+Path || r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("%s %s", r.URL.Path, r.Header.Get("Authorization"))
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(status)
	}))
	defer srv.Close()
	s, err := NewSender(srv.URL+"/cairn/", "secret\n", "", "v1")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Send(t.Context(), Report{Host: "nas"}); err != nil || got.Host != "nas" {
		t.Errorf("%v %+v", err, got)
	}
	status = http.StatusUnauthorized
	if err := s.Send(t.Context(), Report{}); err == nil || !strings.Contains(err.Error(), "revoked") || strings.Contains(err.Error(), "secret") {
		t.Errorf("refused: %v", err)
	}
}

func TestUnit(t *testing.T) {
	for _, line := range []string{"DynamicUser=yes", "LoadCredential=token:/etc/cairn-agent/token", "ExecStart=/usr/local/bin/cairn agent -token-file %d/token"} {
		if !strings.Contains(Unit, line+"\n") {
			t.Errorf("missing %s", line)
		}
	}
	if strings.Contains(Unit, "\nProcSubset") {
		t.Error("ProcSubset hides /proc/stat")
	}
}
