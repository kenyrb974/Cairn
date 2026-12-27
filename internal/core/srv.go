package core

import (
	"strconv"
	"strings"
)

// SRV is the content of an SRV record as zone files write it. What is not
// where it leads stays as it came.
type SRV struct {
	Priority, Weight string
	DNSValue
}

// ParseSRV reads "priority weight port target".
func ParseSRV(content string) (SRV, bool) {
	f := strings.Fields(content)
	if len(f) != 4 {
		return SRV{}, false
	}
	port, err := strconv.ParseUint(f[2], 10, 16)
	target := CleanHost(f[3])
	if err != nil || port == 0 || target == "" {
		return SRV{}, false
	}
	for _, n := range f[:2] {
		if _, err := strconv.ParseUint(n, 10, 16); err != nil {
			return SRV{}, false
		}
	}
	return SRV{f[0], f[1], DNSValue{Target: target, Port: uint16(port)}}, true
}

func (s SRV) String() string {
	return s.Priority + " " + s.Weight + " " + strconv.Itoa(int(s.Port)) + " " + s.Target + "."
}
