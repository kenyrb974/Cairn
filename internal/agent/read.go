package agent

import (
	"bufio"
	"bytes"
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// minDisk leaves out the small file systems a machine starts from.
const minDisk = 1 << 30

// window is how long the processor and the network are averaged: as long as
// the time between two measures of the console, so that it misses nothing.
const window = 5 * time.Minute

// Reader reads the figures of this machine: from /proc and /sys, or from
// Windows (read_windows.go).
type Reader struct {
	Version string

	root   string // "" outside the tests
	statfs func(path string) (used, avail int64, err error)
	now    func() time.Time
	past   []counters
	disks  chan []Disk // an answer the disks still owe
	native system      // nil on Linux
}

// system is what another system than Linux says of itself.
type system interface {
	// describe fills what needs no comparison with an earlier reading,
	// apart from the disks.
	describe(*Report)
	counters(*counters)
	disks() []Disk
}

func NewReader(version string) (*Reader, error) {
	r := &Reader{Version: version, statfs: statfs, now: time.Now}
	return r, r.adapt()
}

// counters only grow since the machine started.
type counters struct {
	at         time.Time
	busy, all  uint64
	in, out    uint64
	cpu, wired bool // read
}

func (r *Reader) file(path string) string {
	b, err := os.ReadFile(filepath.Join(r.root+"/", path))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (r *Reader) glob(pattern string) []string {
	list, _ := filepath.Glob(filepath.Join(r.root+"/", pattern))
	for i, p := range list {
		list[i] = strings.TrimPrefix(p, r.root)
	}
	return list
}

// Read measures now. The processor and the network need two calls.
func (r *Reader) Read() Report {
	out := Report{Version: r.Version}
	if r.native != nil {
		r.native.describe(&out)
	} else {
		r.describe(&out)
	}
	out.Disks = r.disksInTime(5 * time.Second)

	c := r.counters()
	for len(r.past) > 1 && c.at.Sub(r.past[1].at) >= window {
		r.past = r.past[1:]
	}
	if len(r.past) > 0 {
		old := r.past[0]
		if old.cpu && c.cpu && c.all > old.all && c.busy >= old.busy {
			v := min(float64(c.busy-old.busy)/float64(c.all-old.all), 1)
			out.CPU = &v
		}
		if d := c.at.Sub(old.at).Seconds(); d > 0 && old.wired && c.wired && c.in >= old.in && c.out >= old.out {
			in, sent := float64(c.in-old.in)/d, float64(c.out-old.out)/d
			out.NetIn, out.NetOut = &in, &sent
		}
		if c.in < old.in || c.out < old.out { // a card was removed
			r.past = nil
		}
	}
	r.past = append(r.past, c)
	return out
}

func (r *Reader) describe(out *Report) {
	out.Host, out.OS = r.file("/proc/sys/kernel/hostname"), r.os()
	if up, _, _ := strings.Cut(r.file("/proc/uptime"), " "); up != "" {
		v, _ := strconv.ParseFloat(up, 64)
		out.Uptime = int64(v)
	}
	out.MemUsed, out.MemTotal = r.memory()
	out.Sensors, out.Pools, out.Drives = r.sensors(), r.pools(), r.drives()
}

func (r *Reader) os() string {
	for line := range strings.Lines(r.file("/etc/os-release")) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "PRETTY_NAME="); ok {
			return strings.Trim(v, `"'`)
		}
	}
	return ""
}

func (r *Reader) counters() counters {
	c := counters{at: r.now()}
	if r.native != nil {
		r.native.counters(&c)
		return c
	}
	line, _, _ := strings.Cut(r.file("/proc/stat"), "\n")
	// cpu user nice system idle iowait irq softirq steal guest guest_nice;
	// the last two are already in user and nice.
	if f := strings.Fields(line); len(f) >= 5 && f[0] == "cpu" {
		c.cpu = true
		for i, s := range f[1:min(len(f), 9)] {
			v, err := strconv.ParseUint(s, 10, 64)
			if err != nil {
				c.cpu = false
				break
			}
			c.all += v
			if i != 3 && i != 4 { // idle, waiting for a disk
				c.busy += v
			}
		}
	}

	// The cards of the machine, or it would count twice what goes through a
	// bridge. A container has none.
	cards := map[string]bool{}
	for _, p := range r.glob("/sys/class/net/*/device") {
		cards[filepath.Base(filepath.Dir(p))] = true
	}
	for line := range strings.Lines(r.file("/proc/net/dev")) {
		name, rest, ok := strings.Cut(line, ":")
		name = strings.TrimSpace(name)
		f := strings.Fields(rest)
		if !ok || len(f) < 9 || name == "lo" || len(cards) > 0 && !cards[name] {
			continue
		}
		in, err1 := strconv.ParseUint(f[0], 10, 64)
		out, err2 := strconv.ParseUint(f[8], 10, 64)
		if err1 == nil && err2 == nil {
			c.in, c.out, c.wired = c.in+in, c.out+out, true
		}
	}
	return c
}

// memory counts as free what the system can take back, like the cache.
func (r *Reader) memory() (used, total int64) {
	v := map[string]int64{}
	for line := range strings.Lines(r.file("/proc/meminfo")) {
		if f := strings.Fields(line); len(f) >= 2 {
			n, _ := strconv.ParseInt(f[1], 10, 64)
			v[f[0]] = n * 1024
		}
	}
	if v["MemTotal:"] <= 0 || v["MemAvailable:"] <= 0 {
		return 0, 0
	}
	return max(v["MemTotal:"]-v["MemAvailable:"]-r.zfsCache(), 0), v["MemTotal:"]
}

// zfsCache is what ZFS gives back when asked, which the kernel does not count
// as available: often half of the memory of a hypervisor.
func (r *Reader) zfsCache() int64 {
	v := map[string]int64{}
	for line := range strings.Lines(r.file("/proc/spl/kstat/zfs/arcstats")) {
		if f := strings.Fields(line); len(f) == 3 && (f[0] == "size" || f[0] == "c_min") {
			v[f[0]], _ = strconv.ParseInt(f[2], 10, 64)
		}
	}
	return max(v["size"]-v["c_min"], 0)
}

// disksInTime does not wait for a disk that no longer answers.
func (r *Reader) disksInTime(d time.Duration) []Disk {
	if r.disks == nil {
		done := make(chan []Disk, 1)
		r.disks = done
		go func() { done <- r.readDisks() }()
	}
	select {
	case list := <-r.disks:
		r.disks = nil
		return list
	case <-time.After(d):
		return nil
	}
}

// readDisks reads the file systems of the disks of this machine: neither
// those of the network, which can block, nor those in memory. One seen at
// several places counts once, and so do those that share a ZFS pool.
func (r *Reader) readDisks() []Disk {
	if r.native != nil {
		return r.native.disks()
	}
	type volume struct{ mounts []string }
	volumes := map[string]*volume{}
	var order []string
	sc := bufio.NewScanner(bytes.NewReader([]byte(r.file("/proc/self/mounts"))))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 3 {
			continue
		}
		device, mount, kind := unescape(f[0]), unescape(f[1]), f[2]
		switch {
		case kind == "tmpfs" || kind == "ramfs" || kind == "rootfs" || kind == "squashfs" || kind == "iso9660":
			continue
		case kind == "zfs":
			device, _, _ = strings.Cut(device, "/")
			device = "zfs " + device
		case !strings.HasPrefix(device, "/dev/") && mount != "/":
			continue
		}
		if info, err := os.Stat(filepath.Join(r.root+"/", mount)); err == nil && !info.IsDir() {
			continue // a single file, as containers have
		}
		v := volumes[device]
		if v == nil {
			v = &volume{}
			volumes[device] = v
			order = append(order, device)
		}
		v.mounts = append(v.mounts, mount)
	}
	var out []Disk
	for _, device := range order {
		mounts := volumes[device].mounts
		slices.SortStableFunc(mounts, func(a, b string) int { return cmp.Compare(len(a), len(b)) })
		var used, avail int64
		read := false
		for _, m := range mounts {
			u, a, err := r.statfs(m)
			if err != nil {
				continue // a folder this account may not see
			}
			used, avail, read = used+u, max(avail, a), true
			if !strings.HasPrefix(device, "zfs ") {
				break
			}
		}
		if total := used + avail; read && (total >= minDisk || mounts[0] == "/") {
			out = append(out, Disk{Mount: mounts[0], Used: used, Total: total})
		}
	}
	slices.SortStableFunc(out, func(a, b Disk) int {
		if (a.Mount == "/") != (b.Mount == "/") {
			if a.Mount == "/" {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.Total, a.Total)
	})
	return out[:min(len(out), maxDisks)]
}

// raidStates are those of a RAID that works; "broken" means it does not. The
// others are those of one that is stopped.
var raidStates = []string{"clean", "active", "active-idle", "readonly", "read-auto", "write-pending"}

// pools asks the kernel how the ZFS pools and the software RAID are, which
// needs no right and never waits for a disk. ZFS says it since its version 0.8.
func (r *Reader) pools() []Pool {
	var out []Pool
	for _, p := range r.glob("/proc/spl/kstat/zfs/*/state") {
		if state := r.file(p); state != "" && len(out) < maxPools {
			out = append(out, Pool{Kind: PoolZFS, Name: filepath.Base(filepath.Dir(p)), State: state})
		}
	}
	for _, p := range r.glob("/sys/block/md*/md/array_state") {
		dir := filepath.Dir(p)
		state, missing := r.file(p), r.file(dir+"/degraded") // no such file for a RAID that cannot lose a disk
		x := Pool{Kind: PoolRAID, Name: filepath.Base(filepath.Dir(dir)), State: PoolOnline}
		switch {
		case state == "broken",
			// Disks without a RAID: too many are missing for it to start. That
			// is also how the container of a RAID of the BIOS always is.
			state == "inactive" && !strings.HasPrefix(r.file(dir+"/metadata_version"), "external:") && r.file(dir+"/level") != "container":
			x.State = PoolFaulted
		case !slices.Contains(raidStates, state):
			continue
		case missing != "" && missing != "0":
			x.State = PoolDegraded
		}
		if len(out) < maxPools {
			out = append(out, x)
		}
	}
	return out
}

// unescape reads the \040 of /proc/mounts.
func unescape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if v, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

var cpuChips = []string{"coretemp", "k10temp", "k8temp", "zenpower", "cpu_thermal", "soc_thermal"}

// sensors reads the temperatures the kernel already knows.
func (r *Reader) sensors() []Sensor {
	var out []Sensor
	cpu := false
	add := func(s Sensor) {
		if s.Name != "" && plausible(s.Celsius) && len(out) < maxSensors {
			out = append(out, s)
			cpu = cpu || s.Kind == SensorCPU
		}
	}
	for _, dir := range r.glob("/sys/class/hwmon/hwmon*") {
		chip := r.file(dir + "/name")
		kind, name := SensorOther, chip
		switch {
		case slices.Contains(cpuChips, chip):
			kind = SensorCPU
		case chip == "nvme" || chip == "drivetemp":
			kind, name = SensorDisk, r.diskName(dir, chip)
		}
		inputs := r.glob(dir + "/temp*_input")
		labels := make([]string, len(inputs))
		for i, p := range inputs {
			labels[i] = r.file(strings.TrimSuffix(p, "_input") + "_label")
		}
		whole := slices.ContainsFunc(labels, isPackage)
		for i, p := range inputs {
			if whole && strings.HasPrefix(labels[i], "Core ") {
				continue // the package already gives the hottest; 64 cores would hide the other sensors
			}
			if labels[i] == "Tctl" && slices.Contains(labels, "Tdie") {
				continue // the real one plus a margin
			}
			if chip == "nvme" && labels[i] != "" && labels[i] != "Composite" {
				continue // spots inside the disk, that its maker does not compare to its limit
			}
			v, err := strconv.ParseFloat(r.file(p), 64)
			if err != nil {
				continue
			}
			label := labels[i]
			if kind == SensorDisk {
				label = ""
			}
			add(Sensor{Kind: kind, Name: strings.TrimSpace(name + " " + label), Celsius: v / 1000})
		}
	}
	if cpu {
		return out
	}
	// Small boards only have these.
	for _, dir := range r.glob("/sys/class/thermal/thermal_zone*") {
		typ := r.file(dir + "/type")
		if low := strings.ToLower(typ); !strings.Contains(low, "cpu") && !strings.Contains(low, "soc") && low != "x86_pkg_temp" {
			continue
		}
		if v, err := strconv.ParseFloat(r.file(dir+"/temp"), 64); err == nil {
			add(Sensor{Kind: SensorCPU, Name: typ, Celsius: v / 1000})
		}
	}
	return out
}

// isPackage tells the label of a whole Intel processor, by its old name too.
func isPackage(label string) bool {
	return strings.HasPrefix(label, "Package id ") || strings.HasPrefix(label, "Physical id ")
}

// diskName is how the system calls the disk of a sensor: sda, nvme0.
func (r *Reader) diskName(dir, chip string) string {
	if list := r.glob(dir + "/device/block/*"); len(list) > 0 {
		return filepath.Base(list[0])
	}
	if to, err := os.Readlink(filepath.Join(r.root+"/", dir, "device")); err == nil {
		return filepath.Base(to)
	}
	return chip
}
