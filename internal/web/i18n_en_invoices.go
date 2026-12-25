package web

import "maps"

// invoicesEN translates the invoices and refunds pages. It joins catalogEN
// before the init function of i18n_en.go builds the catalog.
var invoicesEN = map[string]string{
	"Toutes les factures de tes clients : payées, à payer, remboursées.": "Every invoice of your customers: paid, to be paid, refunded.",
	"Factures": "Invoices",
	"Factures des systèmes de facturation : à payer, payées, remboursées":                                                         "Invoices of the billing systems: to be paid, paid, refunded",
	"état ; owed = pas encore payée, given = remboursée en tout ou en partie":                                                     "state; owed = not paid yet, given = refunded in full or in part",
	"Note un remboursement, partiel ou total, d'une recette ; known = remboursements déjà inscrits ; Cairn n'envoie pas d'argent": "Records a refund, partial or full, of a receipt; known = refunds already recorded; Cairn sends no money",
	"Payées":                            "Paid",
	"Remboursées, en tout ou en partie": "Refunded, in full or in part",
	"Payé ce mois":                      "Paid this month",
	"Remboursé cette année":             "Refunded this year",
	"d'après le livre des recettes":     "from the receipts book",
	"Client, numéro de facture":         "Customer, invoice number",
	"Remboursée en partie":              "Partly refunded",
	"Remboursée":                        "Refunded",
	"date limite":                       "due date",
	"payée ce jour":                     "paid that day",
	"rendu {{money $i.Refunded}}":       "refunded {{money $i.Refunded}}",
	"Aucune facture ici.":               "No invoice here.",
	"Les factures, automatiques ou manuelles, sont créées par ta facturation : une seule numérotation. Cairn les lit et les suit ici. Une facture créée à la main dans ClientXCMS ou WHMCS apparaît à la lecture suivante.": "Invoices, automatic or manual, are created by your billing system: a single numbering. Cairn reads and follows them here. An invoice created by hand in ClientXCMS or WHMCS shows up at the next reading.",
	"rembourse l'écriture n°":                    "refunds entry no.",
	"remboursé :":                                "refunded:",
	"Rembourser":                                 "Refund",
	"Rembourser l'écriture n°%d":                 "Refund entry no. %d",
	"Remboursement inscrit : écriture n°%d, %s.": "Refund recorded: entry no. %d, %s.",
	"Déjà remboursé":                             "Already refunded",
	"Reste":                                      "Left",
	"Inscrire un remboursement":                  "Record a refund",
	"Seule une recette ni annulée ni déjà remboursée en entier peut être remboursée.": "Only a receipt that is neither cancelled nor already fully refunded can be refunded.",
	"Montant rendu (€)":               "Amount given back (€)",
	"Date du remboursement":           "Refund date",
	"Comme le paiement":               "Same as the payment",
	"Pièce (n° d'avoir…), facultatif": "Document (credit note no.…), optional",
	"Inscrire le remboursement":       "Record the refund",
	"Cairn n'envoie pas d'argent : il note un remboursement déjà fait. Le chiffre d'affaires et les cotisations baissent d'autant. Un avoir laissé sur le solde du client dans la boutique n'est pas un remboursement : ne l'inscris pas ici.": "Cairn sends no money: it records a refund already made. Revenue and contributions go down accordingly. A credit left on the customer's balance in the shop is not a refund: do not record it here.",
	"Remboursement probable":                                      "Likely refund",
	"Noter le remboursement":                                      "Record the refund",
	"Cette écriture n'existe pas.":                                "This entry does not exist.",
	"Le remboursement dépasse ce qu'il reste de cette recette.":   "The refund is larger than what is left of this receipt.",
	"Le remboursement ne peut pas être daté d'avant le paiement.": "The refund cannot be dated before the payment.",
	"Un remboursement de cette recette vient déjà d'être inscrit : vérifie le livre avant de recommencer.": "A refund of this receipt was just recorded: check the ledger before trying again.",
	"Cette recette a un remboursement : annule d'abord le remboursement.":                                  "This receipt has a refund: cancel the refund first.",
	"Montant invalide : écris par exemple 1,50, sans signe moins.":                                         "Invalid amount: write for example 1.50, without a minus sign.",
	"Le remboursement ne peut pas être dans le futur.":                                                     "The refund cannot be in the future.",
	"Motif obligatoire, en 500 caractères au plus.":                                                        "A reason is required, 500 characters at most.",
}

var _ = func() bool { maps.Copy(catalogEN, invoicesEN); return true }()
