package core

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestSameAs(t *testing.T) {
	inv := &Inventory{CollectedAt: time.Now(), Services: []Service{{}}, Kept: &Kept{}}
	same := *inv
	if !inv.SameAs(inv) || !inv.SameAs(&same) {
		t.Error("a copy that shares its lists is not the same")
	}
	for name, change := range map[string]func(*Inventory){
		"time":  func(i *Inventory) { i.CollectedAt = i.CollectedAt.Add(1) },
		"list":  func(i *Inventory) { i.Services = slices.Clone(i.Services) },
		"other": func(i *Inventory) { i.Errors = []CollectError{{}} },
		"kept":  func(i *Inventory) { i.Kept = &Kept{} },
		"known": func(i *Inventory) { i.known = &Inventory{} },
	} {
		o := *inv
		if change(&o); inv.SameAs(&o) {
			t.Errorf("%s: still the same", name)
		}
	}
	if inv.SameAs(nil) {
		t.Error("nil")
	}
	// A field of another shape needs its line in SameAs.
	for f := range reflect.TypeFor[Inventory]().Fields() {
		if k := f.Type.Kind(); k != reflect.Slice && k != reflect.Pointer && f.Name != "CollectedAt" {
			t.Errorf("%s is not compared", f.Name)
		}
	}
}
