package agent

import (
	"encoding/json"
	"reflect"
	"testing"
)

// A machine that was broken into can send anything: what is kept is clean,
// and can be written again as JSON.
func FuzzClean(f *testing.F) {
	for _, s := range []string{`{"version":"1","host":"a","cpu":0.5,"mem_used":1,"mem_total":2,"disks":[{"mount":"/","used":1,"total":2}],"sensors":[{"kind":"cpu","name":"x","celsius":40}]}`,
		`{"host":"\u0000 a \u202e","cpu":-1,"disks":[{"mount":"C:","used":3,"total":2}],"drives":[{"name":"sda","wear":900}]}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		var r Report
		if json.Unmarshal(raw, &r) != nil {
			return
		}
		a := r.Clean()
		if _, err := json.Marshal(a); err != nil {
			t.Error(err)
		}
		if b := a.Clean(); !reflect.DeepEqual(a, b) {
			t.Errorf("not clean: %+v, then %+v", a, b)
		}
	})
}
