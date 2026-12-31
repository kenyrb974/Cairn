package web

import "maps"

// offerProfitEN translates the profitability of each offer.
var offerProfitEN = map[string]string{
	"Par offre": "By offer",
	"Ce que chaque offre et chaque service te laissent vraiment, machine payée.":                                                           "What each offer and each service really leaves you, machine paid.",
	"Rentabilité de chaque offre, catégorie et service actif, par mois, part de la machine comprise ; et ce que coûte la place non vendue": "Profitability of each offer, category and active service, per month, share of the machine included; and what the unsold room costs",
	"Sans offre connue":                            "Without a known offer",
	"Tes services te laissent":                     "Your services leave you",
	"par mois, leur part des machines payée":       "per month, their share of the machines paid",
	"Offres qui perdent de l'argent":               "Offers that lose money",
	"Place non vendue":                             "Unsold room",
	"par mois, payée pour rien":                    "per month, paid for nothing",
	"À perte : {{num .Losing}}":                    "At a loss: {{num .Losing}}",
	"Sans part de machine : {{num .Unshared}}":     "Without a share of a machine: {{num .Unshared}}",
	"Toutes les offres":                            "All offers",
	"Part des machines":                            "Share of the machines",
	"Coût propre à l'offre":                        "Own cost of the offer",
	"Service par service":                          "Service by service",
	"Montants par mois, le moins rentable d'abord": "Amounts per month, the least profitable first",
	"Sa part de machine":                           "Its share of the machine",
	"D'après la mémoire de son serveur":            "From the memory of its server",
	"D'après la taille de son offre":               "From the size of its offer",
	"Part inconnue":                                "Unknown share",
	"Aucun service actif.":                         "No active service.",
	"Catégorie par catégorie":                      "Category by category",
	"Donne une catégorie à tes offres (jeux, web, VPS…) pour les additionner ici :": "Give your offers a category (games, web, VPS…) to add them up here:",
	"Place libre, services suspendus et serveurs sans service":                      "Free room, suspended services and servers without a service",
	"Services de taille inconnue : {{num .Unshared}}. Une partie est à eux.":        "Services of unknown size: {{num .Unshared}}. Part of it is theirs.",
	"Part non vendue":   "Unsold share",
	"Te coûte par mois": "Costs you per month",
	"jeux, web…":        "games, web…",
	"Services sans part de machine : {{num $d.Unshared}}. Leur résultat est trop beau si une machine les héberge : choisis la machine et la taille de leur offre dans les finances.": "Services without a share of a machine: {{num $d.Unshared}}. Their result is too good if a machine hosts them: choose the machine and the size of their offer in the finances.",
	"Chaque service compte pour son dernier paiement, ramené au mois. Sa part de machine : sa taille sur ce que tu comptes vendre sur la machine. La CFE n'est pas comptée.":         "Each service counts for its last payment, brought back to one month. Its share of the machine: its size over what you mean to sell on the machine. CFE is not counted.",
}

var _ = func() bool { maps.Copy(catalogEN, offerProfitEN); return true }()
