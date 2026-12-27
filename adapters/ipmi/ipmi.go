// Package ipmi reads management controllers over IPMI 2.0 (RMCP+), for those
// that are too old for Redfish. Read-only, with the lowest privilege: the
// state of the chassis, and the power and processor temperature of DCMI.
//
// The sensor list is not read: it takes some controllers a minute, and the
// measures come back every five.
package ipmi

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/bougou/go-ipmi/pkg/client"
	"github.com/bougou/go-ipmi/pkg/command/chassis"
	"github.com/bougou/go-ipmi/pkg/command/dcmi"
	"github.com/bougou/go-ipmi/pkg/types"

	"github.com/kenyrb974/cairn/internal/core"
	"github.com/kenyrb974/cairn/internal/gear"
)

type Options struct {
	Name, Hosts    string // Hosts: see gear.Parse
	User, Password string
}

func New(o Options) (*gear.Source, error) {
	return gear.New(o.Name, "ipmi", o.Hosts, func(ctx context.Context, d gear.Device) (core.Usage, string, error) {
		return read(ctx, d, o.User, o.Password)
	})
}

// controller is what is asked of go-ipmi.
type controller interface {
	GetChassisStatus(context.Context) (*chassis.GetChassisStatusResponse, error)
	GetDCMIPowerReading(context.Context) (*dcmi.GetDCMIPowerReadingResponse, error)
	GetDCMITemperatureReadings(context.Context, *dcmi.GetDCMITemperatureReadingsRequest) (*dcmi.GetDCMITemperatureReadingsResponse, error)
}

func read(ctx context.Context, d gear.Device, user, password string) (core.Usage, string, error) {
	at, err := d.Lookup(ctx, 623)
	if err != nil {
		return core.Usage{}, "", err
	}
	c, err := client.NewClient(at.Addr().String(), int(at.Port()), user, password)
	if err != nil {
		return core.Usage{}, "", err
	}
	c.WithInterface(client.InterfaceLanplus).WithMaxPrivilegeLevel(types.PrivilegeLevelUser)
	// Encrypted sessions only: SHA-256, or SHA-1 for the older ones.
	c.WithCipherSuiteID(types.CipherSuiteID17, types.CipherSuiteID3)
	if err := c.Connect(ctx); err != nil {
		var netErr net.Error
		if ctx.Err() != nil || errors.As(err, &netErr) || errors.Is(err, context.DeadlineExceeded) {
			return core.Usage{}, "", fmt.Errorf("%w: %w", gear.ErrSilent, err)
		}
		return core.Usage{}, "", fmt.Errorf("%w: %w", gear.ErrDenied, err)
	}
	defer c.Close(context.WithoutCancel(ctx))
	return ask(ctx, c)
}

func ask(ctx context.Context, c controller) (core.Usage, string, error) {
	var u core.Usage
	st, err := c.GetChassisStatus(ctx)
	if err != nil {
		return u, "", err
	}
	u.Checked = true
	for _, f := range []struct {
		on   bool
		kind string
	}{{st.PowerFault || st.PowerOverload, core.FaultPower}, {st.CollingFanFault, core.FaultFan}, {st.DriveFault, core.FaultDisk}} {
		if f.on {
			u.Faults = append(u.Faults, core.Fault{Kind: f.kind})
		}
	}
	// DCMI is optional: a controller without it refuses the command.
	p, err := c.GetDCMIPowerReading(ctx)
	if err := answered(ctx, err); err != nil {
		return u, "", err
	}
	if err == nil && p.PowerMeasurementActive && p.CurrentPower > 0 {
		v := float64(p.CurrentPower)
		u.Power = &v
	}
	note := ""
	if refused, ok := types.IsResponseError(err); ok && refused.CompletionCode() == types.CodeInsufficientPrivilege {
		note = "les watts sont refusés à un compte « User ». Essaie Redfish si l'appareil le propose."
	}
	t, err := c.GetDCMITemperatureReadings(ctx, &dcmi.GetDCMITemperatureReadingsRequest{SensorType: types.SensorTypeTemperature, EntityID: dcmiCPU})
	if err := answered(ctx, err); err != nil {
		return u, "", err
	}
	if err == nil && st.PowerIsOn {
		for _, x := range t.TemperatureReadings {
			if v := float64(x.TemperatureReading); v > 0 && (u.CPUTemp == nil || v > *u.CPUTemp) {
				u.CPUTemp = &v
			}
		}
	}
	return u, note, nil
}

// dcmiCPU is the processor in the numbering of DCMI.
const dcmiCPU types.EntityID = 0x41

// answered keeps the errors that are no answer: a refusal is one.
func answered(ctx context.Context, err error) error {
	var refused *types.ResponseError
	if err == nil || errors.As(err, &refused) {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("%w: %w", gear.ErrSilent, err)
	}
	return err
}
