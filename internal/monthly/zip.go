package monthly

import (
	"archive/zip"
	"bytes"
	"html/template"
	"io"
	"slices"
	"strings"

	"github.com/kenyrb974/cairn/internal/finance"
)

// Name of the archive.
func (m *Month) Name() string { return "cairn-dossier-" + m.First.Format("2006-01") + ".zip" }

// page is the report as one file, to read or print without Cairn.
var page = template.Must(template.New("report").Parse(`<!doctype html>
<html lang="fr"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Dossier de {{.Label}}</title>
<style>
body{font:15px/1.5 system-ui,sans-serif;color:#1c1f24;background:#fff;max-width:820px;margin:32px auto;padding:0 16px}
h1{font-size:24px;margin:0}h2{font-size:17px;margin:28px 0 8px}p{color:#59616d;margin:4px 0}
div{overflow-x:auto}table{border-collapse:collapse;width:100%}th,td{text-align:right;padding:6px 8px;border-bottom:1px solid #dfe3e8}
th:first-child,td:first-child{text-align:left}th{font-weight:600;font-size:13px}section{break-inside:avoid}
</style></head><body>
<h1>Dossier de {{.Label}}</h1>
<p>Fait par Cairn le {{.Made}}.{{if .Running}} Le mois n'est pas fini : les chiffres vont encore changer.{{end}}</p>
<p>Document de suivi : il ne remplace ni ta comptabilité, ni tes déclarations.</p>
{{range .Sections}}<section><h2>{{.Title}}</h2>
{{if .Rows}}<div><table><thead><tr>{{range .Head}}<th>{{.}}</th>{{end}}</tr></thead><tbody>{{range .Rows}}<tr>{{range .}}<td>{{.}}</td>{{end}}</tr>{{end}}</tbody></table></div>{{end}}
{{with .Note}}<p>{{.}}</p>{{end}}</section>
{{end}}</body></html>
`))

// Zip writes the report and the tables of the choice.
func (m *Month) Zip(w io.Writer, c Choice) error {
	z := zip.NewWriter(w)
	add := func(name string, write func(io.Writer) error) error {
		f, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: m.Made})
		if err != nil {
			return err
		}
		return write(f)
	}
	if len(c.Sections) > 0 {
		if err := add("rapport.html", func(w io.Writer) error {
			return page.Execute(w, map[string]any{"Label": Label(m.First), "Made": m.Made.In(m.src.Loc).Format("02/01/2006 à 15:04"),
				"Running": m.Running, "Sections": m.Sections(c.Sections)})
		}); err != nil {
			return err
		}
	}
	for _, p := range Files {
		if !slices.Contains(c.Files, p.Key) {
			continue
		}
		if err := add(p.Label, func(w io.Writer) error { return m.table(w, p.Key) }); err != nil {
			return err
		}
	}
	return z.Close()
}

func (m *Month) table(w io.Writer, key string) error {
	switch key {
	case "year":
		return finance.WriteReportCSV(w, finance.BuildReport(m.entries, m.src.Settings, finance.Filter{From: m.First.AddDate(0, -11, 0), To: m.First}))
	case "debtors":
		return finance.WriteDebtorsCSV(w, m.debtors)
	}
	list := m.of(map[string]finance.Kind{"receipts": finance.Receipt, "purchases": finance.Purchase, "levies": finance.Levy}[key])
	finance.SortBook(list)
	return finance.WriteLedgerCSV(w, list)
}

// Bytes is Zip in memory.
func (m *Month) Bytes(c Choice) ([]byte, error) {
	var b bytes.Buffer
	err := m.Zip(&b, c)
	return b.Bytes(), err
}

// Contents names what the choice holds, for a message: no figure.
func Contents(c Choice) string {
	var out []string
	for _, x := range []struct {
		all  []Part
		keys []string
	}{{Sections, c.Sections}, {Files, c.Files}} {
		for _, p := range x.all {
			if slices.Contains(x.keys, p.Key) {
				out = append(out, p.Label)
			}
		}
	}
	return strings.Join(out, ", ")
}
