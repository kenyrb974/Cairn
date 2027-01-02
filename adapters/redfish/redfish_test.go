package redfish

import (
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/gear"
)

// ilo answers like an iLO 5 or an iDRAC 9: the Power and Thermal pages.
var ilo = map[string]string{
	"/redfish/v1/Systems":   `{"Members":[{"@odata.id":"/redfish/v1/Systems/1"}]}`,
	"/redfish/v1/Systems/1": `{"HostName":"pve1.lan","Status":{"State":"Enabled","Health":"OK","HealthRollup":"Warning"},"ProcessorSummary":{"Status":{"Health":"OK"}},"MemorySummary":{"Status":{"HealthRollup":"OK"}}}`,
	"/redfish/v1/Chassis":   `{"Members":[{"@odata.id":"/redfish/v1/Chassis/1"},{"@odata.id":"/redfish/v1/Chassis/Bay"}]}`,
	"/redfish/v1/Chassis/1": `{"Power":{"@odata.id":"/redfish/v1/Chassis/1/Power"},"Thermal":{"@odata.id":"/redfish/v1/Chassis/1/Thermal"},"PowerSubsystem":{"@odata.id":"/redfish/v1/Chassis/1/PowerSubsystem"}}`,
	"/redfish/v1/Chassis/1/Power": `{"PowerControl":[{"PowerConsumedWatts":344,"PowerCapacityWatts":800}],
		"PowerSupplies":[{"Name":"PSU 1","Status":{"State":"Enabled","Health":"Critical"}},{"Name":"PSU 2","Status":{"State":"Absent","Health":"Critical"}}]}`,
	"/redfish/v1/Chassis/1/Thermal": `{"Temperatures":[{"Name":"01-Inlet Ambient","PhysicalContext":"Intake","ReadingCelsius":71,"Status":{"Health":"OK"}},
		{"Name":"02-CPU 1","PhysicalContext":"CPU","ReadingCelsius":41,"Status":{"Health":"OK"}},{"Name":"03-CPU 2","PhysicalContext":"CPU","ReadingCelsius":null,"Status":{"State":"Absent"}}],
		"Fans":[{"FanName":"Fan 3","Status":{"State":"Enabled","Health":"Warning"}}]}`,
	"/redfish/v1/Chassis/Bay":       `{"Power":{"@odata.id":"/redfish/v1/Chassis/Bay/Power"}}`,
	"/redfish/v1/Chassis/Bay/Power": `{"PowerControl":[{"PowerConsumedWatts":20}]}`,
}

// recent answers with the pages that replace them since 2020.
var recent = map[string]string{
	"/redfish/v1/Systems":                                   `{"Members":[{"@odata.id":"/redfish/v1/Systems/1"}]}`,
	"/redfish/v1/Systems/1":                                 `{"HostName":"","Status":{"Health":"Critical"}}`,
	"/redfish/v1/Chassis":                                   `{"Members":[{"@odata.id":"/redfish/v1/Chassis/1"}]}`,
	"/redfish/v1/Chassis/1":                                 `{"PowerSubsystem":{"@odata.id":"/redfish/v1/Chassis/1/PowerSubsystem"},"ThermalSubsystem":{"@odata.id":"/redfish/v1/Chassis/1/ThermalSubsystem"},"EnvironmentMetrics":{"@odata.id":"/redfish/v1/Chassis/1/EnvironmentMetrics"}}`,
	"/redfish/v1/Chassis/1/EnvironmentMetrics":              `{"PowerWatts":{"Reading":212.5}}`,
	"/redfish/v1/Chassis/1/PowerSubsystem/PowerSupplies":    `{"Members":[{"@odata.id":"/redfish/v1/Chassis/1/PowerSubsystem/PowerSupplies/0"}]}`,
	"/redfish/v1/Chassis/1/PowerSubsystem/PowerSupplies/0":  `{"Name":"PSU 0","Status":{"State":"Enabled","Health":"OK"}}`,
	"/redfish/v1/Chassis/1/ThermalSubsystem/ThermalMetrics": `{"TemperatureReadingsCelsius":[{"DeviceName":"CPU1 Temp","Reading":55},{"DeviceName":"Inlet","Reading":60}]}`,
}

func serve(t *testing.T, pages map[string]string) *httptest.Server {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "cairn" || p != "secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		page, ok := pages[r.URL.Path]
		if r.Method != http.MethodGet || !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if to, ok := strings.CutPrefix(page, "to "); ok {
			http.Redirect(w, r, to, http.StatusFound)
			return
		}
		w.Write([]byte(page))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func host(srv *httptest.Server) string { return strings.TrimPrefix(srv.URL, "https://") }

func pin(srv *httptest.Server) string { return " sha256:" + gear.Fingerprint(srv.Certificate().Raw) }

func usage(t *testing.T, o Options) (core.Usage, error) {
	t.Helper()
	o.Name = "rack"
	if o.User == "" {
		o.User, o.Password = "cairn", "secret"
	}
	a, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	list, err := a.Usage(t.Context())
	if err != nil {
		return core.Usage{}, err
	}
	return list[0], nil
}

func TestUsage(t *testing.T) {
	srv := serve(t, ilo)
	u, err := usage(t, Options{Hosts: host(srv) + pin(srv)})
	if err != nil {
		t.Fatal(err)
	}
	if u.Name != "pve1.lan" || u.Power == nil || *u.Power != 344 || u.CPUTemp == nil || *u.CPUTemp != 41 || !u.Checked {
		t.Errorf("%+v", u)
	}
	if len(u.Faults) != 2 || u.Faults[0] != (core.Fault{Kind: core.FaultFan, Part: "Fan 3"}) || u.Faults[1] != (core.Fault{Kind: core.FaultPower, Part: "PSU 1"}) {
		t.Errorf("%+v", u.Faults)
	}

	srv = serve(t, recent)
	u, err = usage(t, Options{Hosts: host(srv) + " web1" + pin(srv)})
	if err != nil {
		t.Fatal(err)
	}
	if u.Name != "web1" || u.Power == nil || *u.Power != 212.5 || u.CPUTemp == nil || *u.CPUTemp != 55 || len(u.Faults) != 1 || u.Faults[0].Kind != core.FaultHardware {
		t.Errorf("%+v", u)
	}
}

// The values come from records of real servers.
func TestMakers(t *testing.T) {
	one := func(chassis string, more map[string]string) core.Usage {
		t.Helper()
		pages := map[string]string{
			"/redfish/v1/Systems":    `{"Members":[{"@odata.id":"/redfish/v1/Systems/1/"}]}`,
			"/redfish/v1/Systems/1/": `{"Status":{"Health":"OK"}}`,
			"/redfish/v1/Chassis":    `{"Members":[{"@odata.id":"/redfish/v1/Chassis/1/"}]}`,
			"/redfish/v1/Chassis/1/": chassis,
		}
		for k, v := range more {
			pages[k] = v
		}
		srv := serve(t, pages)
		u, err := usage(t, Options{Hosts: host(srv) + pin(srv)})
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	old := `{"Power":{"@odata.id":"/redfish/v1/Chassis/1/Power"},"Thermal":{"@odata.id":"/redfish/v1/Chassis/1/Thermal"}}`
	u := one(old, map[string]string{ // Supermicro
		"/redfish/v1/Chassis/1/Thermal": `{"Temperatures":[{"Name":"CPU1 Temp","PhysicalContext":"CPU","ReadingCelsius":44},{"Name":"CPU1_VRMIN Temp","PhysicalContext":"CPU","ReadingCelsius":50},{"Name":"S0 SOC VRD Temp","PhysicalContext":"CPU","ReadingCelsius":56}]}`})
	if u.CPUTemp == nil || *u.CPUTemp != 44 {
		t.Errorf("regulators: %+v", u.CPUTemp)
	}
	for _, oem := range []string{"Hpe", "Hp"} {
		supply := `{"Name":"HpeServerPowerSupply","Status":{"State":"UnavailableOffline","Health":"Warning"},"Oem":{"` + oem + `":{"BayNumber":2}}}`
		u = one(old, map[string]string{"/redfish/v1/Chassis/1/Power": `{"PowerSupplies":[` + supply + `]}`})
		if len(u.Faults) != 1 || u.Faults[0].Part != "PSU 2" {
			t.Errorf("%s: %+v", oem, u.Faults)
		}
	}
	// A Dell, with the slash that HPE puts at the end.
	u = one(`{"PowerSubsystem":{"@odata.id":"/redfish/v1/Chassis/1/PowerSubsystem/"},"ThermalSubsystem":{"@odata.id":"/redfish/v1/Chassis/1/ThermalSubsystem/"}}`, map[string]string{
		"/redfish/v1/Chassis/1/PowerSubsystem/PowerSupplies":    `{"Members":[{"@odata.id":"/redfish/v1/Chassis/1/PowerSubsystem/PowerSupplies/0"}]}`,
		"/redfish/v1/Chassis/1/PowerSubsystem/PowerSupplies/0":  `{"Name":"PS1","Status":{"State":"Enabled","Health":"Critical"}}`,
		"/redfish/v1/Chassis/1/ThermalSubsystem/ThermalMetrics": `{"TemperatureReadingsCelsius":[{"DeviceName":"Internal","Reading":39,"DataSourceUri":"/redfish/v1/Chassis/1/Sensors/CPU2Temp"},{"DeviceName":"Exhaust","Reading":60,"DataSourceUri":"/redfish/v1/Chassis/1/Sensors/SystemBoardExhaustTemp"}]}`})
	if u.CPUTemp == nil || *u.CPUTemp != 39 || len(u.Faults) != 1 || u.Faults[0].Part != "PS1" {
		t.Errorf("Dell: %+v %+v", u.CPUTemp, u.Faults)
	}
}

// The password only goes to the device that was recognised, and its API.
func TestTrust(t *testing.T) {
	srv, other := serve(t, ilo), serve(t, ilo)
	var cert *gear.CertError
	if _, err := usage(t, Options{Hosts: host(srv)}); !errors.As(err, &cert) || " sha256:"+cert.Print != pin(srv) {
		t.Errorf("unknown certificate: %v", err)
	}
	if _, err := usage(t, Options{Hosts: host(srv) + " sha256:" + strings.Repeat("0", 64)}); !errors.As(err, &cert) {
		t.Errorf("another certificate: %v", err)
	}
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	if _, err := usage(t, Options{Hosts: host(srv), CA: ca}); err != nil {
		t.Errorf("with its authority: %v", err)
	}
	if _, err := usage(t, Options{Hosts: host(srv) + pin(srv), User: "cairn", Password: "wrong"}); !errors.Is(err, gear.ErrDenied) {
		t.Errorf("wrong password: %v", err)
	}
	for _, elsewhere := range []string{"to " + other.URL + "/redfish/v1/Systems", `{"Members":[{"@odata.id":"//` + host(other) + `/x"}]}`,
		`{"Members":[{"@odata.id":"/redfish/v1/../../admin"}]}`} {
		srv := serve(t, map[string]string{"/redfish/v1/Systems": elsewhere})
		if u, err := usage(t, Options{Hosts: host(srv) + pin(srv)}); err == nil {
			t.Errorf("%s followed: %+v", elsewhere, u)
		}
	}
}
