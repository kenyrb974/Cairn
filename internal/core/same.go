package core

import "reflect"

// SameAs reports whether two inventories hold the very same lists, not equal
// ones: what was worked out from one is then true of the other. Keep the
// first inventory as long as the answer matters.
func (inv *Inventory) SameAs(o *Inventory) bool {
	if inv == o {
		return true
	}
	if inv == nil || o == nil || !inv.CollectedAt.Equal(o.CollectedAt) {
		return false
	}
	a, b := reflect.ValueOf(inv).Elem(), reflect.ValueOf(o).Elem()
	for i := range a.NumField() {
		switch x, y := a.Field(i), b.Field(i); x.Kind() {
		case reflect.Slice:
			if x.Len() != y.Len() || x.Pointer() != y.Pointer() {
				return false
			}
		case reflect.Pointer:
			if x.Pointer() != y.Pointer() {
				return false
			}
		}
	}
	return true
}
