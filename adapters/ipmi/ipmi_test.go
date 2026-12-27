package ipmi

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/bougou/go-ipmi/pkg/command/chassis"
	"github.com/bougou/go-ipmi/pkg/command/dcmi"
	"github.com/bougou/go-ipmi/pkg/types"

	"github.com/kenyrb974/cairn/internal/core"
)

type fake struct {
	st            chassis.GetChassisStatusResponse
	power         []byte // the answer as it is on the wire
	powerErr      error
	temperatures  []int8
	temperatureOf types.EntityID
}

func (f *fake) GetChassisStatus(context.Context) (*chassis.GetChassisStatusResponse, error) {
	return &f.st, nil
}

func (f *fake) GetDCMIPowerReading(context.Context) (*dcmi.GetDCMIPowerReadingResponse, error) {
	var r dcmi.GetDCMIPowerReadingResponse
	if f.powerErr != nil {
		return &r, f.powerErr
	}
	return &r, r.Unpack(f.power)
}

func (f *fake) GetDCMITemperatureReadings(_ context.Context, q *dcmi.GetDCMITemperatureReadingsRequest) (*dcmi.GetDCMITemperatureReadingsResponse, error) {
	f.temperatureOf = q.EntityID
	if f.temperatures == nil {
		return nil, types.NewResponseError(0xC1, "invalid command")
	}
	var r dcmi.GetDCMITemperatureReadingsResponse
	for _, v := range f.temperatures {
		r.TemperatureReadings = append(r.TemperatureReadings, dcmi.DCMITemperatureReading{TemperatureReading: v})
	}
	return &r, nil
}

// reading is an answer to Get Power Reading: 236 W now, measured when the
// last byte says so.
func reading(active byte) []byte {
	return []byte{0xDC, 236, 0, 10, 0, 0x90, 1, 200, 0, 0, 0, 0, 0, 0xE8, 3, 0, 0, active}
}

func TestAsk(t *testing.T) {
	f := &fake{st: chassis.GetChassisStatusResponse{PowerIsOn: true, CollingFanFault: true, PowerFault: true}, power: reading(0x40), temperatures: []int8{48, 53, -1}}
	u, note, err := ask(t.Context(), f)
	if err != nil || note != "" || u.Power == nil || *u.Power != 236 || u.CPUTemp == nil || *u.CPUTemp != 53 || !u.Checked || f.temperatureOf != 0x41 ||
		!reflect.DeepEqual(u.Faults, []core.Fault{{Kind: core.FaultPower}, {Kind: core.FaultFan}}) {
		t.Errorf("%+v %q %v", u, note, err)
	}

	// Nothing measured: nothing shown.
	u, _, err = ask(t.Context(), &fake{power: reading(0)})
	if err != nil || u.Power != nil || u.CPUTemp != nil || len(u.Faults) != 0 || !u.Checked {
		t.Errorf("%+v %v", u, err)
	}
	u, note, err = ask(t.Context(), &fake{powerErr: types.NewResponseError(types.CodeInsufficientPrivilege, "")})
	if err != nil || u.Power != nil || note == "" {
		t.Errorf("%+v %q %v", u, note, err)
	}
	if _, _, err = ask(t.Context(), &fake{powerErr: errors.New("connection lost")}); err == nil {
		t.Error("a lost connection is no answer")
	}
}
