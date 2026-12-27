package mongostore

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func consoleScript(t *testing.T) string {
	js, err := os.ReadFile("../../../deploy/mongo-console.js")
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(js), "\r\n", "\n")
}

func scriptList(t *testing.T, js, name string) []string {
	m := regexp.MustCompile(`(?s)const ` + name + ` = \[(.*?)\];`).FindStringSubmatch(js)
	if m == nil {
		t.Fatalf("no list %q in the script", name)
	}
	var list []string
	for _, w := range regexp.MustCompile(`"([^"]*)"`).FindAllStringSubmatch(m[1], -1) {
		list = append(list, w[1])
	}
	slices.Sort(list)
	return list
}

// A new collection goes in the script too, or Cairn could not write to it.
func TestConsoleScriptCollections(t *testing.T) {
	js := consoleScript(t)
	want := slices.DeleteFunc(slices.Concat(collections, notSaved, []string{"meta"}), func(c string) bool { return slices.Contains(appendOnly, c) })
	slices.Sort(want)
	if got := scriptList(t, js, "changed"); !slices.Equal(got, want) {
		t.Errorf("script %v\n  code %v", got, want)
	}
	if got := scriptList(t, js, "appendOnly"); !slices.Equal(got, appendOnly) {
		t.Errorf("append only: script %v, code %v", got, appendOnly)
	}
	if !strings.Contains(js, `const trial = "`+trialPrefix+`"`) {
		t.Error("another prefix for the restore tests")
	}
}

func give(db, coll string, actions ...string) privilege {
	var p privilege
	p.Resource.DB, p.Resource.Collection, p.Actions = &db, &coll, actions
	return p
}

func TestRights(t *testing.T) {
	js := consoleScript(t)
	narrow := privileges{give("cairn", "", scriptList(t, js, "everywhere")...)}
	for _, c := range scriptList(t, js, "changed") {
		narrow = append(narrow, give("cairn", c, scriptList(t, js, "change")...))
	}
	if r := rightsOf(narrow, "cairn"); !r.AppendOnly || r.Restore || len(r.Missing) > 0 {
		t.Errorf("as the script makes it: %+v", r)
	}
	wide := privileges{give("cairn", "", "find", "insert", "update", "remove", "createIndex", "dropIndex", "dropCollection", "renameCollectionSameDB")}
	if r := rightsOf(wide, "cairn"); r.AppendOnly || !r.Restore || len(r.Missing) > 0 {
		t.Errorf("readWrite: %+v", r)
	}
	if r := rightsOf(wide, "other"); len(r.Missing) == 0 {
		t.Errorf("on another database: %+v", r)
	}
	for _, more := range []privilege{give("cairn", "audit", "createIndex"), give("", "", "remove"), give("cairn", "", "grantRole"), give("cairn", "ledger", "anyAction")} {
		if r := rightsOf(append(slices.Clone(narrow), more), "cairn"); r.AppendOnly {
			t.Errorf("with %v on %q.%q: still append only", more.Actions, *more.Resource.DB, *more.Resource.Collection)
		}
	}
	// An older script does not know the last collection.
	if r := rightsOf(narrow[:len(narrow)-1], "cairn"); !slices.Equal(r.Missing, []string{"update on users", "remove on users", "createIndex on users"}) {
		t.Errorf("an older script: %v", r.Missing)
	}
}

func TestLeavesClear(t *testing.T) {
	for host, want := range map[string]bool{
		"127.0.0.1:27017": false, "[::1]:27017": false, "localhost:27017": false, "mongo:27017": false, "/tmp/mongodb-27017.sock": false,
		"10.0.0.4:27017": true, "db.example.net:27017": true, "db.example.net": true,
	} {
		if got := leavesClear([]string{"localhost:27017", host}, false); got != want {
			t.Errorf("%s: %v", host, got)
		}
		if leavesClear([]string{host}, true) {
			t.Errorf("%s: with TLS", host)
		}
	}
}

func TestAccountRights(t *testing.T) {
	s := openTest(t, "rights")
	r, err := s.AccountRights(t.Context())
	if err != nil || len(r.Missing) > 0 {
		t.Fatalf("%+v, %v", r, err)
	}
	if !strings.Contains(os.Getenv("CAIRN_TEST_MONGO_URI"), "@") && !r.Open {
		t.Errorf("no account: %+v", r)
	}
}

func TestSameKeys(t *testing.T) {
	doc := func(d bson.D) bson.Raw {
		b, err := bson.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	a := doc(bson.D{{Key: "target", Value: 1}, {Key: "time", Value: -1}})
	if !sameKeys(a, doc(bson.D{{Key: "target", Value: 1.0}, {Key: "time", Value: int64(-1)}})) {
		t.Error("the type of a number counts")
	}
	for _, d := range []bson.D{{{Key: "target", Value: 1}}, {{Key: "time", Value: -1}, {Key: "target", Value: 1}}, {{Key: "target", Value: 1}, {Key: "time", Value: 1}}} {
		if sameKeys(a, doc(d)) {
			t.Errorf("%v taken for the same", d)
		}
	}
}
