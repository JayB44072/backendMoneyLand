package organisation

import "testing"

// Ce paquet est la source de vérité partagée entre le backend, le desktop et le
// mobile. Une incohérence ici se propage partout sans être détectée.

func TestChaqueAgenceEstComplete(t *testing.T) {
	if len(Agences) == 0 {
		t.Fatal("aucune agence définie")
	}

	vus := make(map[string]bool, len(Agences))
	for _, a := range Agences {
		if a.Code == "" {
			t.Errorf("agence %q sans code", a.Nom)
		}
		if a.Nom == "" {
			t.Errorf("agence %q sans nom", a.Code)
		}
		if a.Telephone == "" {
			t.Errorf("agence %s sans téléphone", a.Code)
		}
		if vus[a.Code] {
			t.Errorf("code %s attribué à deux agences", a.Code)
		}
		vus[a.Code] = true
	}
}

func TestUnSeulSiege(t *testing.T) {
	// Le siège est la source de vérité du réseau : deux sièges rendraient la
	// synchronisation ambiguë, zéro la rendrait impossible.
	var sieges int
	for _, a := range Agences {
		if a.Type == SiteSiege {
			sieges++
		}
	}
	if sieges != 1 {
		t.Errorf("%d sièges déclarés, il en faut exactement un", sieges)
	}
}

func TestSiegeCorrespondAUneAgence(t *testing.T) {
	siege := Siege()
	if _, ok := AgenceParCode(siege.Code); !ok {
		t.Errorf("le siège %s ne figure pas dans la liste des agences", siege.Code)
	}
}

func TestCodeAgenceValide(t *testing.T) {
	for _, a := range Agences {
		if !CodeAgenceValide(a.Code) {
			t.Errorf("l'agence %s n'est pas reconnue par CodeAgenceValide", a.Code)
		}
	}
	for _, inconnu := range []string{"", "XXX", "dla", "DLA "} {
		if CodeAgenceValide(inconnu) {
			t.Errorf("%q ne devrait pas être un code d'agence valide", inconnu)
		}
	}
}

func TestChaqueRoleAUnLibelle(t *testing.T) {
	// Un rôle sans libellé s'afficherait sous sa forme technique dans
	// l'interface — « comite_credit_general » au lieu de son intitulé.
	roles := []Role{
		RoleDirectionGenerale, RoleDirecteurAgence, RoleRepresentantDirecteur,
		RoleComiteCreditAgence, RoleComiteCreditGeneral,
		RoleGuichetiere, RoleCaissiere, RoleAgentCollecte, RoleClient,
	}
	for _, r := range roles {
		if LibelleRole[r] == "" {
			t.Errorf("le rôle %s n'a pas de libellé", r)
		}
	}
}

func TestRolesReseauSontDuPersonnel(t *testing.T) {
	// Un rôle réseau échappe au cloisonnement par agence : il ne peut pas être
	// un client.
	for _, r := range []Role{RoleDirectionGenerale, RoleComiteCreditGeneral} {
		if !RoleReseau(r) {
			t.Errorf("%s devrait être un rôle réseau", r)
		}
		if !EstPersonnel(r) {
			t.Errorf("%s devrait appartenir au personnel", r)
		}
	}

	// Les rôles d'agence ne doivent pas voir tout le réseau.
	for _, r := range []Role{RoleGuichetiere, RoleCaissiere, RoleAgentCollecte, RoleComiteCreditAgence} {
		if RoleReseau(r) {
			t.Errorf("%s ne devrait pas voir tout le réseau", r)
		}
	}
}

func TestClientNEstPasPersonnel(t *testing.T) {
	if EstPersonnel(RoleClient) {
		t.Error("un client ne fait pas partie du personnel")
	}
}

// ─── Conditions d'adhésion ───────────────────────────────────────────────────

func TestConditionsAdhesionCoherentes(t *testing.T) {
	// Le montant annoncé au client doit correspondre à la somme de ses parts,
	// sans quoi le guichet encaisserait un montant différent de l'affiché.
	for code, c := range Conditions {
		if c.Code != code {
			t.Errorf("%s : le code interne est %s", code, c.Code)
		}
		if c.Libelle == "" {
			t.Errorf("%s : sans libellé", code)
		}
		if c.MontantTotal <= 0 {
			t.Errorf("%s : montant total %d invalide", code, c.MontantTotal)
		}
		if c.MinimumEnCompte < 0 {
			t.Errorf("%s : minimum en compte %d négatif", code, c.MinimumEnCompte)
		}
		// Les frais ne peuvent pas dépasser ce qu'on demande au client.
		if c.FraisAdhesion > c.MontantTotal {
			t.Errorf("%s : frais %d supérieurs au total %d", code, c.FraisAdhesion, c.MontantTotal)
		}
	}
}

// TestMontantOuvertureSuitLaPlaquette fige les montants imprimés sur la
// plaquette commerciale. Ce sont les sommes réellement réclamées au guichet :
// une dérive silencieuse ferait payer au client autre chose que l'annoncé.
func TestMontantOuvertureSuitLaPlaquette(t *testing.T) {
	attendu := map[CodeProduit]int64{
		ProduitEAV: 8_900, // 2 500 + 1 000 + 400 + 5 000
		ProduitEAT: 8_900,
		ProduitEAP: 8_900,
		ProduitCC:  3_900, // 2 500 + 1 000 + 400, sans minimum en compte
		ProduitCS:  3_900,
		ProduitCA:  29_000, // 5 000 + 10 000 + 4 000 + 10 000
		ProduitCE:  24_000, // 5 000 + 10 000 + 4 000 + 5 000
	}

	for code, montant := range attendu {
		c, ok := Conditions[code]
		if !ok {
			t.Errorf("%s : aucune condition d'adhésion", code)
			continue
		}
		if got := c.MontantOuverture(); got != montant {
			t.Errorf("%s : montant d'ouverture %d, attendu %d", code, got, montant)
		}
		// Le détail doit reconstituer le total annoncé, poste par poste.
		somme := c.FraisAdhesion + c.PartSocialeMin + c.FondsSolidarite + c.MinimumEnCompte
		if somme != montant {
			t.Errorf("%s : le détail donne %d, le total annoncé %d", code, somme, montant)
		}
	}
}

func TestQualiteSocietaire(t *testing.T) {
	// Usager tant que la part sociale n'est pas complétée à 14 000 FCFA.
	if q := Qualite(0); q != QualiteUsager {
		t.Errorf("sans part sociale : %s, attendu usager", q)
	}
	if q := Qualite(PartSocialeMembreComplete - VersementPartSociale); q != QualiteUsager {
		t.Errorf("part sociale incomplète : %s, attendu usager", q)
	}
	if q := Qualite(PartSocialeMembreComplete); q != QualiteMembre {
		t.Errorf("part sociale complétée : %s, attendu membre", q)
	}
}

func TestTousLesProduitsOntDesConditions(t *testing.T) {
	produits := []CodeProduit{
		ProduitEAV, ProduitEAT, ProduitEAP, ProduitCC, ProduitCS, ProduitCA, ProduitCE,
	}
	for _, p := range produits {
		if _, ok := Conditions[p]; !ok {
			t.Errorf("aucune condition d'adhésion pour le produit %s", p)
		}
		if !ProduitValide(string(p)) {
			t.Errorf("le produit %s n'est pas reconnu par ProduitValide", p)
		}
	}
}

func TestProduitValideRejetteLInconnu(t *testing.T) {
	for _, inconnu := range []string{"", "XX", "eav", "EAV "} {
		if ProduitValide(inconnu) {
			t.Errorf("%q ne devrait pas être un produit valide", inconnu)
		}
	}
}

// ─── Seuils ──────────────────────────────────────────────────────────────────

func TestSeuilsPositifs(t *testing.T) {
	if SeuilRetraitValidationDGDefaut <= 0 {
		t.Error("le seuil de validation DG doit être positif")
	}
	if SeuilCreditComiteGeneralDefaut <= 0 {
		t.Error("le seuil du comité général doit être positif")
	}
}

func TestComiteCompetentAuSeuilExact(t *testing.T) {
	// Le montant pile au seuil reste au comité d'agence : « supérieur à » et
	// non « supérieur ou égal ». Une confusion ici déplacerait des dossiers
	// vers le mauvais comité.
	seuil := SeuilCreditComiteGeneralDefaut

	if ComiteCompetent(seuil, seuil) != ComiteAgence {
		t.Error("un montant égal au seuil relève du comité d'agence")
	}
	if ComiteCompetent(seuil+1, seuil) != ComiteGeneral {
		t.Error("un montant dépassant le seuil relève du comité général")
	}
	if ComiteCompetent(1, seuil) != ComiteAgence {
		t.Error("un petit montant relève du comité d'agence")
	}
}

// ─── Crédits ─────────────────────────────────────────────────────────────────

func TestTypesCreditCouvrentLesPlafonds(t *testing.T) {
	// TypesCredit sert à parcourir la gamme dans un ordre déterministe. S'il
	// diverge de PlafondCredit, un produit disparaîtrait des écrans.
	if len(TypesCredit) != len(PlafondCredit) {
		t.Errorf("%d types énumérés pour %d plafonds", len(TypesCredit), len(PlafondCredit))
	}

	for _, tc := range TypesCredit {
		if _, ok := PlafondCredit[tc]; !ok {
			t.Errorf("le type %s figure dans TypesCredit sans plafond", tc)
		}
	}
}

func TestPlafondsCreditPositifs(t *testing.T) {
	for tc, plafond := range PlafondCredit {
		if plafond <= 0 {
			t.Errorf("%s : plafond %d invalide", tc, plafond)
		}
	}
}

func TestTypeCreditValide(t *testing.T) {
	for _, tc := range TypesCredit {
		if !TypeCreditValide(string(tc)) {
			t.Errorf("le type %s n'est pas reconnu", tc)
		}
	}
	for _, inconnu := range []string{"", "Inconnu", "scolaire"} {
		if TypeCreditValide(inconnu) {
			t.Errorf("%q ne devrait pas être un type de crédit valide", inconnu)
		}
	}
}
