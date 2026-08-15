// Package organisation est la source de vérité du réseau MoneyLand Finances
// côté backend. Il reflète mobile/.../constants/organisation.ts et
// desktop/src/partage/organisation.ts — les trois doivent rester alignés.
package organisation

const (
	AppNom            = "MyMOFI"
	InstitutionNom    = "MoneyLand Finances"
	InstitutionSlogan = "Votre partenaire financier"
	EmailEntreprise   = "moneyland@gmail.com"
	SiteWeb           = "www.moneylandfinances.com"
)

// ─── Réseau d'agences ───────────────────────────────────────────────────────

type StatutAgence string

const (
	AgenceOuverte     StatutAgence = "ouverte"
	AgenceEnOuverture StatutAgence = "en_ouverture"
)

type TypeSite string

const (
	SiteSiege  TypeSite = "siege"
	SiteAgence TypeSite = "agence"
)

type Agence struct {
	Code      string `json:"code"`
	Nom       string `json:"nom"`
	Ville     string `json:"ville"`
	Lieu      string `json:"lieu,omitempty"`
	Telephone string `json:"telephone"`
	// Deuxième ligne, quand l'agence en dispose.
	TelephoneSecondaire string       `json:"telephoneSecondaire,omitempty"`
	Type                TypeSite     `json:"type"`
	Statut              StatutAgence `json:"statut"`
}

var Agences = []Agence{
	{Code: "DLA", Nom: "Agence Douala", Ville: "Douala", Lieu: "Immeuble Sky Hotel", Telephone: "+237 672 71 69 18", TelephoneSecondaire: "+237 667 49 43 21", Type: SiteSiege, Statut: AgenceOuverte},
	{Code: "LOUM", Nom: "Agence Loum", Ville: "Loum", Lieu: "Carrefour Ngodi", Telephone: "+237 681 13 30 24", Type: SiteAgence, Statut: AgenceOuverte},
	{Code: "KRB", Nom: "Agence Kribi", Ville: "Kribi", Lieu: "Immeuble Atlantic Hotel", Telephone: "+237 691 66 79 87", Type: SiteAgence, Statut: AgenceOuverte},
	{Code: "BSA", Nom: "Agence Bansoa", Ville: "Bansoa", Lieu: "Chefferie, Marché", Telephone: "+237 672 39 59 29", Type: SiteAgence, Statut: AgenceOuverte},
	{Code: "PKM", Nom: "Agence Penka-Michel", Ville: "Penka-Michel", Lieu: "Centre Urbain", Telephone: "+237 670 65 70 49", TelephoneSecondaire: "+237 658 97 57 15", Type: SiteAgence, Statut: AgenceOuverte},
	{Code: "BLS", Nom: "Agence Balessing", Ville: "Balessing", Lieu: "Carrefour", Telephone: "+237 656 23 12 12", Type: SiteAgence, Statut: AgenceOuverte},
}

// Contact reprend les coordonnées du réseau imprimées sur la plaquette.
var Contact = struct {
	Telephones []string `json:"telephones"`
	Email      string   `json:"email"`
	Facebook   string   `json:"facebook"`
	SiteWeb    string   `json:"siteWeb"`
}{
	Telephones: []string{"+237 677 71 69 18", "+237 667 49 43 21", "+237 658 97 57 15"},
	Email:      "c.moneyland@gmail.com",
	Facebook:   "Moneyland finances",
	SiteWeb:    "www.moneylandfinances.com",
}

// Partenaires affichés sur la plaquette commerciale.
var Partenaires = []string{
	"Afriland First Bank",
	"CCA Bank",
	"BGFI Bank",
	"SCB Cameroun",
	"Sanlam Insurance",
	"Direct Money Transfer",
	"MTN Mobile Money",
	"Orange Money",
}

// AgenceParCode retourne l'agence correspondante, ou false si le code est inconnu.
func AgenceParCode(code string) (Agence, bool) {
	for _, a := range Agences {
		if a.Code == code {
			return a, true
		}
	}
	return Agence{}, false
}

// CodeAgenceValide indique si un code d'agence existe dans le réseau.
func CodeAgenceValide(code string) bool {
	_, ok := AgenceParCode(code)
	return ok
}

// Siege retourne le site siège du réseau.
func Siege() Agence {
	for _, a := range Agences {
		if a.Type == SiteSiege {
			return a
		}
	}
	return Agences[0]
}

// ─── Rôles ──────────────────────────────────────────────────────────────────

type Role string

const (
	RoleDirectionGenerale     Role = "direction_generale"
	RoleDirecteurAgence       Role = "directeur_agence"
	RoleRepresentantDirecteur Role = "representant_directeur"
	RoleComiteCreditAgence    Role = "comite_credit_agence"
	RoleComiteCreditGeneral   Role = "comite_credit_general"
	RoleGuichetiere           Role = "guichetiere"
	RoleCaissiere             Role = "caissiere"
	RoleAgentCollecte         Role = "agent_collecte"
	RoleClient                Role = "client"
)

var LibelleRole = map[Role]string{
	RoleDirectionGenerale:     "Direction Générale",
	RoleDirecteurAgence:       "Directeur / Chef d'agence",
	RoleRepresentantDirecteur: "Représentant du directeur",
	RoleComiteCreditAgence:    "Comité de crédit d'agence",
	RoleComiteCreditGeneral:   "Comité de crédit général",
	RoleGuichetiere:           "Guichetière",
	RoleCaissiere:             "Caissière",
	RoleAgentCollecte:         "Agent de collecte",
	RoleClient:                "Client",
}

// RoleValide indique si la chaîne correspond à un rôle connu.
func RoleValide(r string) bool {
	_, ok := LibelleRole[Role(r)]
	return ok
}

// EstPersonnel distingue le personnel (code d'accès) des clients (code PIN).
func EstPersonnel(r Role) bool {
	return r != RoleClient
}

// RoleReseau indique si le rôle intervient sur l'ensemble du réseau plutôt que
// sur une seule agence. Ces rôles siègent à Douala mais statuent sur les
// dossiers de toutes les agences : ils ne sont donc pas liés à un poste précis.
func RoleReseau(r Role) bool {
	return r == RoleDirectionGenerale || r == RoleComiteCreditGeneral
}

// ─── Seuils métier (valeurs de repli) ───────────────────────────────────────
// La source réelle est preferences.configuration_systeme. Ces constantes ne
// servent que si la configuration est injoignable au démarrage.

const (
	SeuilRetraitValidationDGDefaut int64 = 500_000
	SeuilCreditComiteGeneralDefaut int64 = 1_000_000
)

type Comite string

const (
	ComiteAgence  Comite = "comite_agence"
	ComiteGeneral Comite = "comite_general"
)

// ComiteCompetent détermine quel comité statue sur une demande de crédit.
func ComiteCompetent(montant, seuil int64) Comite {
	if montant > seuil {
		return ComiteGeneral
	}
	return ComiteAgence
}

// ─── Produits de compte ─────────────────────────────────────────────────────

type CodeProduit string

const (
	ProduitEAV CodeProduit = "EAV" // épargne classique
	ProduitEAT CodeProduit = "EAT" // épargne à terme
	ProduitEAP CodeProduit = "EAP" // épargne à périodicité / tontine
	ProduitCC  CodeProduit = "CC"  // compte chèque
	ProduitCS  CodeProduit = "CS"  // compte salaire
	ProduitCA  CodeProduit = "CA"  // compte association / GIC
	ProduitCE  CodeProduit = "CE"  // compte entreprise
)

// ConditionsAdhesion reprend la plaquette commerciale officielle.
type ConditionsAdhesion struct {
	Code            CodeProduit `json:"code"`
	Libelle         string      `json:"libelle"`
	MontantTotal    int64       `json:"montantTotal"`
	FraisAdhesion   int64       `json:"fraisAdhesion"`
	PartSocialeMin  int64       `json:"partSocialeMin"`
	FondsSolidarite int64       `json:"fondsSolidarite"`
	MinimumEnCompte int64       `json:"minimumEnCompte"`
}

var Conditions = map[CodeProduit]ConditionsAdhesion{
	ProduitEAV: {ProduitEAV, "Compte d'épargne classique", 3_900, 2_500, 1_000, 400, 5_000},
	ProduitEAT: {ProduitEAT, "Compte d'épargne à terme", 3_900, 2_500, 1_000, 400, 5_000},
	ProduitEAP: {ProduitEAP, "Compte d'épargne à périodicité / tontine", 3_900, 2_500, 1_000, 400, 5_000},
	ProduitCC:  {ProduitCC, "Compte chèque", 3_900, 2_500, 1_000, 400, 0},
	ProduitCS:  {ProduitCS, "Compte salaire / virement salaire", 3_900, 2_500, 1_000, 400, 0},
	ProduitCA:  {ProduitCA, "Compte association / GIC", 19_000, 5_000, 10_000, 4_000, 10_000},
	ProduitCE:  {ProduitCE, "Compte entreprise", 19_000, 5_000, 10_000, 4_000, 5_000},
}

// MontantOuverture est la somme totale à apporter pour ouvrir le compte :
// frais d'adhésion, part sociale et fonds de solidarité, plus le minimum qui
// doit rester en compte.
//
// C'est le montant annoncé sur la plaquette (8 900 FCFA pour une épargne) —
// MontantTotal seul ne couvre que les frais.
func (c ConditionsAdhesion) MontantOuverture() int64 {
	return c.MontantTotal + c.MinimumEnCompte
}

// ─── Usager et membre ───────────────────────────────────────────────────────

// QualiteSocietaire distingue deux statuts souvent confondus :
//
//	usager — a simplement ouvert un compte. Il a droit aux services de la
//	         microfinance classique (intérêts sur ses dépôts, crédits…).
//	membre — usager qui a en plus acquis des parts sociales. Il touche les
//	         dividendes, accède aux avantages socio-économiques et participe
//	         à la gestion de sa microfinance.
//
// On devient membre en complétant sa part sociale à 14 000 FCFA, par
// versements successifs de 1 000 FCFA.
type QualiteSocietaire string

const (
	QualiteUsager QualiteSocietaire = "usager"
	QualiteMembre QualiteSocietaire = "membre"

	PartSocialeMembreComplete int64 = 14_000
	VersementPartSociale      int64 = 1_000
)

// Qualite déduit le statut à partir des parts sociales déjà versées.
func Qualite(partsSocialesCumulees int64) QualiteSocietaire {
	if partsSocialesCumulees >= PartSocialeMembreComplete {
		return QualiteMembre
	}
	return QualiteUsager
}

// ProduitValide indique si le code produit existe.
func ProduitValide(c string) bool {
	_, ok := Conditions[CodeProduit(c)]
	return ok
}

// ─── Types de crédit ────────────────────────────────────────────────────────

type TypeCredit string

const (
	CreditScolaire     TypeCredit = "Scolaire"
	CreditAgropastoral TypeCredit = "Agropastoral"
	CreditCommercial   TypeCredit = "Commercial"
	CreditBayamSellam  TypeCredit = "Bayam-sellam"
	CreditMotoTaxi     TypeCredit = "Moto-taxi"
	CreditEquipement   TypeCredit = "Équipement"
	CreditImmobilier   TypeCredit = "Immobilier"
	CreditDivers       TypeCredit = "Divers"
)

var PlafondCredit = map[TypeCredit]int64{
	CreditScolaire:     1_000_000,
	CreditAgropastoral: 2_500_000,
	CreditCommercial:   2_000_000,
	CreditBayamSellam:  500_000,
	CreditMotoTaxi:     1_500_000,
	CreditEquipement:   3_000_000,
	CreditImmobilier:   10_000_000,
	CreditDivers:       500_000,
}

// TypesCredit énumère les produits de crédit dans l'ordre de la plaquette
// commerciale. Permet de parcourir la gamme sans dépendre de l'ordre
// d'itération d'une map, qui n'est pas déterministe en Go.
var TypesCredit = []TypeCredit{
	CreditScolaire,
	CreditAgropastoral,
	CreditCommercial,
	CreditBayamSellam,
	CreditMotoTaxi,
	CreditEquipement,
	CreditImmobilier,
	CreditDivers,
}

// TypeCreditValide indique si le type de crédit existe.
func TypeCreditValide(t string) bool {
	_, ok := PlafondCredit[TypeCredit(t)]
	return ok
}
