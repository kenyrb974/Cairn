package extension

import (
	"cmp"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Semver is a Semantic Versioning 2.0.0 version. Build metadata is refused:
// two archives of the same version must not differ.
type Semver struct {
	Major, Minor, Patch int
	Pre                 string
}

var semverRE = regexp.MustCompile(`^(0|[1-9]\d{0,8})\.(0|[1-9]\d{0,8})\.(0|[1-9]\d{0,8})(?:-((?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*)(?:\.(?:0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*))*))?$`)

func ParseSemver(s string) (Semver, error) {
	m := semverRE.FindStringSubmatch(s)
	if m == nil || len(s) > 64 {
		return Semver{}, fmt.Errorf("version %q invalide : attendu MAJEUR.MINEUR.CORRECTIF, par exemple 1.2.0", s)
	}
	var v Semver
	v.Major, _ = strconv.Atoi(m[1]) // at most 9 digits
	v.Minor, _ = strconv.Atoi(m[2])
	v.Patch, _ = strconv.Atoi(m[3])
	v.Pre = m[4]
	return v, nil
}

func (v Semver) String() string {
	s := fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Pre != "" {
		s += "-" + v.Pre
	}
	return s
}

// Compare orders versions as the specification says (section 11).
func (v Semver) Compare(o Semver) int {
	if c := cmp.Or(cmp.Compare(v.Major, o.Major), cmp.Compare(v.Minor, o.Minor), cmp.Compare(v.Patch, o.Patch)); c != 0 {
		return c
	}
	switch {
	case v.Pre == o.Pre:
		return 0
	case v.Pre == "":
		return 1
	case o.Pre == "":
		return -1
	}
	a, b := strings.Split(v.Pre, "."), strings.Split(o.Pre, ".")
	for i := range min(len(a), len(b)) {
		if c := comparePre(a[i], b[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(a), len(b))
}

func comparePre(a, b string) int {
	na, nb := isDigits(a), isDigits(b)
	switch {
	case na && nb: // no leading zero: the longer one is larger
		return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
	case na:
		return -1
	case nb:
		return 1
	}
	return strings.Compare(a, b)
}

func isDigits(s string) bool { return strings.Trim(s, "0123456789") == "" }

// Constraint is a list of conditions that must all hold, e.g.
// ">=1.2.0, <2.0.0" or "^1.2.0" (same major version; same minor below 1.0.0).
type Constraint struct {
	raw   string
	conds []cond
}

type cond struct {
	op string
	v  Semver
}

func ParseConstraint(s string) (Constraint, error) {
	c := Constraint{raw: s}
	for part := range strings.SplitSeq(s, ",") {
		part = strings.TrimSpace(part)
		op := "="
		for _, o := range []string{">=", "<=", ">", "<", "^", "="} {
			if rest, ok := strings.CutPrefix(part, o); ok {
				op, part = o, strings.TrimSpace(rest)
				break
			}
		}
		v, err := ParseSemver(part)
		if err != nil {
			return Constraint{}, fmt.Errorf("contrainte %q : %w", s, err)
		}
		c.conds = append(c.conds, cond{op, v})
	}
	return c, nil
}

func (c Constraint) String() string { return c.raw }

func (c Constraint) Allows(v Semver) bool {
	for _, k := range c.conds {
		d := v.Compare(k.v)
		var ok bool
		switch k.op {
		case "=":
			ok = d == 0
		case ">=":
			ok = d >= 0
		case "<=":
			ok = d <= 0
		case ">":
			ok = d > 0
		case "<":
			ok = d < 0
		case "^":
			ok = d >= 0 && v.Major == k.v.Major && (v.Major > 0 || v.Minor == k.v.Minor)
		}
		if !ok {
			return false
		}
	}
	return true
}
