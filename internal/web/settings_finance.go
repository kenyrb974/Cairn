package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kenyrb974/cairn/internal/finance"
	"github.com/kenyrb974/cairn/internal/settings"
)

// The finance form works on url.Values, so that a refused form comes back
// exactly as it was typed. Rows of a table share their field names: every
// input of a row is always sent, so the lists stay aligned.

const blankRows = 3

type financeFormData struct {
	V          url.Values
	Activities []option
	Every      []option
	Methods    [][2]string
	Accounts   []string
	Nodes      []map[string]string
	Offers     []map[string]string
	Recurring  []map[string]string
	Rounding   []option
	Machines   []option // of the inventory
	Version    int
	Origin     settings.Origin
	Error      string
	Back       string // the page that sent here
}

var (
	nodeCols      = []string{"name", "panel", "rent", "license", "other", "capacity", "since", "until", "inventory"}
	offerCols     = []string{"name", "node", "size", "mode", "price", "margin", "extra", "products", "category"}
	recurringCols = []string{"name", "category", "monthly", "since", "until"}
)

func amountText(c finance.Cents) string {
	if c == 0 {
		return ""
	}
	return strings.Replace(c.Decimal(), ".", ",", 1)
}

func percentText(f float64) string {
	return strings.Replace(strconv.FormatFloat(f, 'f', -1, 64), ".", ",", 1)
}

func sizeText(f float64) string {
	if f == 0 {
		return ""
	}
	return percentText(f)
}

func dateText(d finance.Date) string {
	if d.IsZero() {
		return ""
	}
	return d.Format("2006-01-02")
}

func financeValues(f *finance.Settings) url.Values {
	v := url.Values{}
	if f == nil {
		v.Set("activity", "bic_services")
		return v
	}
	v.Set("activity", f.Activity)
	v.Set("creation", dateText(f.CreationDate))
	if f.VersementLiberatoire {
		v.Set("vl", "1")
	}
	if f.RateOverride != nil {
		v.Set("rate", percentText(*f.RateOverride))
	}
	if f.ACRE != nil {
		v.Set("acre_rate", percentText(f.ACRE.Rate))
		v.Set("acre_until", dateText(f.ACRE.Until))
	}
	if f.CFE.LastAmount != nil {
		v.Set("cfe_last", strings.Replace(f.CFE.LastAmount.Decimal(), ".", ",", 1))
	}
	if f.CFE.MinimumBase != nil {
		v.Set("cfe_base", strings.Replace(f.CFE.MinimumBase.Decimal(), ".", ",", 1))
	}
	if f.CFE.CommuneRate != 0 {
		v.Set("cfe_rate", percentText(f.CFE.CommuneRate))
	}
	v.Set("ceiling", amountText(f.MicroCeiling))
	v.Set("vat", amountText(f.VATFranchise))
	if f.VariableCostPct != 0 {
		v.Set("variable", percentText(f.VariableCostPct))
	}
	if p := f.Pricing; p != nil {
		v.Set("margin", percentText(p.Margin))
		v.Set("payment_fee", amountText(p.PaymentFee))
		v.Set("rounding", p.Rounding)
	}
	if c := f.Cash; c != nil {
		v.Set("cash_balance", strings.Replace(c.Balance.Decimal(), ".", ",", 1))
		v.Set("cash_on", dateText(c.On))
		v.Set("cash_floor", amountText(c.Floor))
	}
	if d := f.Dues; d != nil {
		v.Set("dues", d.Contributions)
		v.Set("dues_since", dateText(d.Since))
		v.Set("dues_method", d.Method)
		v.Set("dues_account", d.Account)
		if d.CFE {
			v.Set("dues_cfe", "1")
		}
	}
	row := func(prefix string, cols []string, vals ...string) {
		for i, c := range cols {
			v.Add(prefix+"_"+c, vals[i])
		}
	}
	for _, n := range f.Nodes {
		row("node", nodeCols, n.Name, n.Panel, amountText(n.Rent), amountText(n.License), amountText(n.Other), sizeText(n.Capacity), dateText(n.Since), dateText(n.Until), n.Inventory)
	}
	for _, o := range f.Offers {
		margin := ""
		if o.Margin != nil {
			margin = percentText(*o.Margin)
		}
		row("offer", offerCols, o.Name, o.Node, sizeText(o.Size), o.PriceMode, amountText(o.Price), margin, amountText(o.Extra), strings.Join(o.Products, ", "), o.Category)
	}
	for _, c := range f.Recurring {
		row("rec", recurringCols, c.Name, c.Category, amountText(c.Monthly), dateText(c.Since), dateText(c.Until))
	}
	return v
}

// formRows cuts the lists of a table back into rows.
func formRows(v url.Values, prefix string, cols []string) []map[string]string {
	out := make([]map[string]string, len(v[prefix+"_name"]))
	for i := range out {
		out[i] = map[string]string{}
		for _, c := range cols {
			if l := v[prefix+"_"+c]; i < len(l) {
				out[i][c] = strings.TrimSpace(l[i])
			}
		}
	}
	return out
}

func filled(row map[string]string) bool {
	for _, v := range row {
		if v != "" {
			return true
		}
	}
	return false
}

func withBlanks(rows []map[string]string) []map[string]string {
	rows = slices.DeleteFunc(rows, func(r map[string]string) bool { return !filled(r) })
	for range blankRows {
		rows = append(rows, map[string]string{})
	}
	return rows
}

// financeFromForm turns the form into settings. base keeps what the form
// does not show.
func financeFromForm(v url.Values, base *finance.Settings) (*finance.Settings, error) {
	f := &finance.Settings{}
	if base != nil {
		cp := *base
		f = &cp
	}
	var problem error
	bad := func(msg string) {
		if problem == nil {
			problem = settings.UserError(msg)
		}
	}
	get := func(k string) string { return strings.TrimSpace(v.Get(k)) }
	amount := func(s string) finance.Cents {
		if s == "" {
			return 0
		}
		c, err := finance.ParseEUR(s)
		if err != nil || c < 0 {
			bad("Un montant est illisible : écris par exemple 12,50.")
		}
		return c
	}
	percent := func(s string) float64 {
		if s == "" {
			return 0
		}
		p, err := strconv.ParseFloat(strings.Replace(strings.TrimSpace(strings.TrimSuffix(s, "%")), ",", ".", 1), 64)
		if err != nil || !(p >= 0 && p <= 100) {
			bad("Un pourcentage est illisible : écris un nombre entre 0 et 100, par exemple 21,2.")
			return 0
		}
		return p
	}
	margin := func(s string) float64 {
		p, ok := parsePercent(s, 1000)
		if !ok {
			bad("Une marge est illisible : écris un nombre entre 0 et 1000, par exemple 30.")
			return 0
		}
		return p
	}
	size := func(s string) float64 {
		if s == "" {
			return 0
		}
		g, err := strconv.ParseFloat(strings.Replace(s, ",", ".", 1), 64)
		if err != nil || !(g > 0 && g <= 1_000_000) {
			bad("Une taille en Go est illisible : écris un nombre, par exemple 6 ou 0,5.")
			return 0
		}
		return g
	}
	date := func(s string) finance.Date {
		if s == "" {
			return finance.Date{}
		}
		t, err := time.Parse("2006-01-02", s)
		if err != nil {
			bad("Une date est illisible.")
		}
		return finance.Date{Time: t}
	}

	f.Regime, f.Activity = "micro", get("activity")
	if _, ok := finance.DefaultRates[f.Activity]; !ok {
		bad("Choisis ton activité.")
	}
	if f.CreationDate = date(get("creation")); f.CreationDate.IsZero() {
		bad("Indique la date de création de ton activité : la CFE en dépend.")
	}
	f.VersementLiberatoire = get("vl") != ""
	f.RateOverride = nil
	if r := get("rate"); r != "" {
		p := percent(r)
		f.RateOverride = &p
	}
	f.ACRE = nil
	if get("acre_rate") != "" || get("acre_until") != "" {
		f.ACRE = &finance.ACRE{Until: date(get("acre_until")), Rate: percent(get("acre_rate"))}
		if get("acre_rate") == "" || f.ACRE.Until.IsZero() {
			bad("ACRE : indique le taux réduit et la date de fin, ou laisse les deux vides.")
		}
	}
	f.CFE = finance.CFE{CommuneRate: percent(get("cfe_rate"))}
	if a := get("cfe_last"); a != "" {
		c := amount(a)
		f.CFE.LastAmount = &c
	}
	if a := get("cfe_base"); a != "" {
		c := amount(a)
		f.CFE.MinimumBase = &c
	}
	f.MicroCeiling, f.VATFranchise, f.VariableCostPct = amount(get("ceiling")), amount(get("vat")), percent(get("variable"))
	f.Pricing = nil
	if get("margin") != "" {
		f.Pricing = &finance.Pricing{Margin: margin(get("margin")), PaymentFee: amount(get("payment_fee")), Rounding: get("rounding")}
	} else if get("payment_fee") != "" {
		bad("Calcul des prix : indique la marge voulue, ou laisse aussi les frais fixes vides.")
	}
	f.Dues = nil
	if c := get("dues"); c != "" || get("dues_cfe") != "" {
		f.Dues = &finance.DuesSettings{Contributions: c, Since: date(get("dues_since")), Method: get("dues_method"), Account: get("dues_account"), CFE: get("dues_cfe") != ""}
		if f.Dues.Since.IsZero() {
			bad("Échéances : indique à partir de quelle date Cairn doit les suivre.")
		}
	}

	f.Cash = nil
	if b := get("cash_balance"); b != "" {
		c, err := finance.ParseEUR(b) // an overdraft is a balance too
		if err != nil {
			bad("Un montant est illisible : écris par exemple 12,50.")
		}
		if f.Cash = (&finance.CashPoint{Balance: c, On: date(get("cash_on")), Floor: amount(get("cash_floor"))}); f.Cash.On.IsZero() {
			bad("Trésorerie : indique la date du solde.")
		}
	} else if get("cash_floor") != "" {
		bad("Trésorerie : indique le solde de tes comptes, ou laisse aussi le seuil vide.")
	}

	f.Nodes, f.Offers, f.Recurring = nil, nil, nil
	seen, capacity := map[string]bool{}, map[string]float64{}
	named := func(row map[string]string) bool {
		if !filled(row) {
			return false
		}
		if row["name"] == "" {
			bad("Une ligne remplie n'a pas de nom. Pour retirer une ligne, vide toutes ses cases.")
		}
		return true
	}
	for _, r := range formRows(v, "node", nodeCols) {
		if !named(r) {
			continue
		}
		if seen[r["name"]] {
			bad("Deux machines portent le même nom.")
		}
		seen[r["name"]], capacity[r["name"]] = true, size(r["capacity"])
		f.Nodes = append(f.Nodes, finance.NodeCost{Name: r["name"], Inventory: r["inventory"], Panel: r["panel"], Rent: amount(r["rent"]), License: amount(r["license"]),
			Other: amount(r["other"]), Capacity: size(r["capacity"]), Since: date(r["since"]), Until: date(r["until"])})
	}
	for _, r := range formRows(v, "offer", offerCols) {
		if !named(r) {
			continue
		}
		if r["node"] != "" && !seen[r["node"]] {
			bad("Une offre est rattachée à une machine absente de la liste des machines.")
		}
		o := finance.Offer{Name: r["name"], Price: amount(r["price"]), Node: r["node"], Size: size(r["size"]), PriceMode: r["mode"], Extra: amount(r["extra"]), Category: r["category"]}
		if r["margin"] != "" {
			m := margin(r["margin"])
			o.Margin = &m
		}
		if o.PriceMode == finance.PriceCalculated && (f.Pricing == nil || o.Size == 0 || capacity[o.Node] == 0) {
			bad("Un prix calculé a besoin de la marge voulue, de la taille de l'offre et de la capacité de sa machine.")
		}
		for _, p := range strings.Split(r["products"], ",") {
			if p = strings.TrimSpace(p); p != "" {
				o.Products = append(o.Products, p)
			}
		}
		f.Offers = append(f.Offers, o)
	}
	for _, r := range formRows(v, "rec", recurringCols) {
		if named(r) {
			f.Recurring = append(f.Recurring, finance.Recurring{Name: r["name"], Category: r["category"], Monthly: amount(r["monthly"]), Since: date(r["since"]), Until: date(r["until"])})
		}
	}
	if problem != nil {
		return nil, problem
	}
	if err := f.Validate(); err != nil {
		return nil, err
	}
	return f, nil
}

func (s *Server) renderFinanceForm(w http.ResponseWriter, r *http.Request, status int, v url.Values, version int, problem string) {
	d := financeFormData{V: v, Version: version, Origin: s.Settings.FinanceOrigin(), Error: problem, Back: backParam(r, ""), Methods: formMethods, Accounts: s.accounts(r.Context()),
		Activities: options(v.Get("activity"), "bic_services", "Prestations de services (hébergement)", "bic_sales", "Vente de marchandises",
			"bnc", "Profession libérale", "bnc_cipav", "Profession libérale, caisse Cipav"),
		Rounding: options(v.Get("rounding"), finance.RoundNone, roundingTexts[finance.RoundNone], finance.RoundHalf, roundingTexts[finance.RoundHalf], finance.RoundUnit, roundingTexts[finance.RoundUnit]),
		Every:    options(v.Get("dues"), "", "Ne pas suivre", finance.Monthly, "Tous les mois", finance.Quarterly, "Tous les trimestres"),
		Nodes:    withBlanks(formRows(v, "node", nodeCols)), Offers: withBlanks(formRows(v, "offer", offerCols)), Recurring: withBlanks(formRows(v, "rec", recurringCols))}
	if inv, _, err := s.loadInventory(r.Context()); err == nil {
		for _, n := range inv.Nodes {
			if n.Ref.Manual() {
				continue // its cost is on its own page
			}
			label := n.Name
			if label == "" {
				label = n.FQDN
			}
			d.Machines = append(d.Machines, option{Value: n.Ref.String(), Label: label})
		}
	}
	s.render(w, r, status, "settings_finance", s.settingsView(r, "Finances", d))
}

func (s *Server) financeSettings(w http.ResponseWriter, r *http.Request) {
	f, err := s.Settings.Finance()
	problem := ""
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		s.Logf("web: finance: %v", err)
		problem = "Les réglages actuels sont illisibles : remplis ce formulaire pour les remplacer."
	}
	v := financeValues(f)
	// "Add the cost" of a machine: its line is ready to be filled.
	if ref := r.URL.Query().Get("machine"); ref != "" && !slices.Contains(v["node_inventory"], ref) {
		if inv, _, err := s.loadInventory(r.Context()); err == nil {
			for _, n := range inv.Nodes {
				if n.Ref.String() == ref && !n.Ref.Manual() {
					for _, c := range nodeCols {
						v.Add("node_"+c, map[string]string{"name": firstNonEmpty(n.Name, n.FQDN), "panel": n.Ref.System, "inventory": ref}[c])
					}
				}
			}
		}
	}
	s.renderFinanceForm(w, r, http.StatusOK, v, s.Settings.State().FinanceMeta.Version, problem)
}

func (s *Server) financeSettingsSave(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		s.settingsRefused(w, r, "Formulaire illisible : recommence.", financePath)
		return
	}
	version := formVersion(r)
	base, _ := s.Settings.Finance()
	f, err := financeFromForm(r.PostForm, base)
	if err == nil {
		ctx, cancel := s.detached(r)
		defer cancel()
		actor := viewerOf(r).Name()
		err = s.audited(ctx, actor, "settings.finance", "setting:"+settings.KeyFinance, "", func() error {
			return s.Settings.SaveFinance(ctx, f, version, actor)
		})
	}
	if err != nil {
		s.renderFinanceForm(w, r, http.StatusUnprocessableEntity, r.PostForm, version, s.settingError(err))
		return
	}
	s.notify(r, &flash{Tone: "ok", Title: "Finances enregistrées.", Lines: priceChanges(base, f, s.today())})
	http.Redirect(w, r, backParam(r, financePath), http.StatusSeeOther)
}

func (s *Server) financeSettingsReset(w http.ResponseWriter, r *http.Request) {
	s.changeSetting(w, r, "settings.remove", "setting:"+settings.KeyFinance, "", "Réglages de la console retirés : finance.json s'applique à nouveau s'il existe.", financePath, false,
		func(ctx context.Context, _ string) error { return s.Settings.Remove(ctx, settings.KeyFinance) })
}
