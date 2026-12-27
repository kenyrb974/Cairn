package agent

import (
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func (r *Reader) adapt() error {
	r.native = windowsSystem{}
	return nil
}

// windowsSystem asks Windows with calls that any account may make. It gives
// no temperature: the ones it has need administrator rights, and are rarely
// those of the processor.
type windowsSystem struct{}

var (
	kernel32         = windows.NewLazySystemDLL("kernel32.dll")
	getSystemTimes   = kernel32.NewProc("GetSystemTimes")
	globalMemoryInfo = kernel32.NewProc("GlobalMemoryStatusEx")
)

// memoryStatus is MEMORYSTATUSEX.
type memoryStatus struct {
	length, load                                       uint32
	total, avail, totalPage, availPage, totalV, availV uint64
	availExtended                                      uint64
}

func (windowsSystem) describe(out *Report) {
	out.Host, _ = os.Hostname()
	out.OS = windowsName()
	out.Uptime = int64(windows.DurationSinceBoot().Seconds())
	m := memoryStatus{}
	m.length = uint32(unsafe.Sizeof(m))
	if ok, _, _ := globalMemoryInfo.Call(uintptr(unsafe.Pointer(&m))); ok != 0 && m.avail <= m.total {
		out.MemUsed, out.MemTotal = int64(m.total-m.avail), int64(m.total)
	}
}

func windowsName() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err != nil {
		return "Windows"
	}
	defer k.Close()
	name, _, _ := k.GetStringValue("ProductName")
	release, _, _ := k.GetStringValue("DisplayVersion")
	if windows.RtlGetVersion().BuildNumber >= 22000 { // Windows 11 still calls itself 10 there
		name = strings.Replace(name, "Windows 10", "Windows 11", 1)
	}
	if name == "" {
		name = "Windows"
	}
	return strings.TrimSpace(name + " " + release)
}

func (windowsSystem) counters(c *counters) {
	var idle, kernel, user windows.Filetime // kernel holds idle
	if ok, _, _ := getSystemTimes.Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user))); ok != 0 {
		ticks := func(t windows.Filetime) uint64 { return uint64(t.HighDateTime)<<32 | uint64(t.LowDateTime) }
		c.all = ticks(kernel) + ticks(user)
		c.busy, c.cpu = c.all-ticks(idle), true
	}

	var table *windows.MibIfTable2
	if windows.GetIfTable2Ex(windows.MibIfTableNormal, &table) != nil {
		return
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))
	// The cards of the machine, or the traffic of a virtual switch would
	// count twice.
	const hardware, filter = 1, 2 // of InterfaceAndOperStatusFlags
	for _, row := range unsafe.Slice(&table.Table[0], table.NumEntries) {
		if row.InterfaceAndOperStatusFlags&hardware != 0 && row.InterfaceAndOperStatusFlags&filter == 0 && row.Type != windows.IF_TYPE_SOFTWARE_LOOPBACK {
			c.in, c.out, c.wired = c.in+row.InOctets, c.out+row.OutOctets, true
		}
	}
}

// disks reads the drives that have a letter and are neither removable nor on
// the network.
func (windowsSystem) disks() []Disk {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	own := strings.ToUpper(os.Getenv("SystemDrive"))
	if !isDrive(own) {
		own = "C:"
	}
	var first, out []Disk
	for i := range 26 {
		if mask&(1<<i) == 0 {
			continue
		}
		name := string(rune('A'+i)) + ":"
		root, err := windows.UTF16PtrFromString(name + `\`)
		if err != nil || windows.GetDriveType(root) != windows.DRIVE_FIXED {
			continue
		}
		var avail, total, free uint64
		if windows.GetDiskFreeSpaceEx(root, &avail, &total, &free) != nil || free > total {
			continue // locked by BitLocker, for example
		}
		d := Disk{Mount: name, Used: int64(total - free), Total: int64(total - free + min(avail, free))}
		switch {
		case name == own:
			d.Mount = "/"
			first = append(first, d)
		case d.Total >= minDisk:
			out = append(out, d)
		}
	}
	out = append(first, out...)
	return out[:min(len(out), maxDisks)]
}
