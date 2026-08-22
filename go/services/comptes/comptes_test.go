package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/moneyland/mymofi/shared/organisation"
)

// ─── Normalisation du téléphone ──────────────────────────────────────────────

func TestNormaliserTelephone(t *testing.T) {
	// Un même client saisit son numéro de dix façons différentes selon
	// l'agent qui l'enregistre. Sans normalisation, il se retrouverait avec
	// plusieurs fiches et ses comptes seraient dispersés.
	cas := []struct {
		nom     string
		entree  string
		attendu string
	}{
		{"numéro nu", "677716918", "677716918"},
		{"avec espaces", "677 71 69 18", "677716918"},
		{"avec tirets", "677-71-69-18", "677716918"},
		{"avec indicatif", "237677716918", "677716918"},
		{"indicatif et plus", "+237 677 71 69 18", "677716918"},
		{"avec points", "677.71.69.18", "677716918"},
		{"parenthèses", "(237) 677716918", "677716918"},
		{"chaîne vide", "", ""},
		{"lettres seules", "abc", ""},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			if obtenu := normaliserTelephone(c.entree); obtenu != c.attendu {
				t.Errorf("normaliserTelephone(%q) = %q, attendu %q", c.entree, obtenu, c.attendu)
			}
		})
	}
}

func TestNormalisationConvergente(t *testing.T) {
	// Toutes ces écritures désignent le même abonné : elles doivent produire
	// la même clé, sinon la recherche de doublon échoue.
	memesNumeros := []string{
		"677716918", "677 71 69 18", "+237677716918",
		"237 677 71 69 18", "(+237) 677-71-69-18",
	}

	reference := normaliserTelephone(memesNumeros[0])
	for _, variante := range memesNumeros[1:] {
		if obtenu := normaliserTelephone(variante); obtenu != reference {
			t.Errorf("%q donne %q au lieu de %q", variante, obtenu, reference)
		}
	}
}

// ─── Pièces justificatives requises ──────────────────────────────────────────

func TestDocumentsRequisParProduit(t *testing.T) {
	// Une pièce oubliée dans cette liste ne serait jamais réclamée au client,
	// et le dossier partirait en validation incomplet.
	//
	// Le plan de localisation n'en fait pas partie : c'est une coordonnée GPS
	// relevée à l'inscription, pas un document à scanner. L'y laisser créait
	// une pièce que le mobile ne pouvait jamais déposer, et qui bloquait donc
	// toute transmission au chef d'agence.
	commun := []string{"cni_recto", "cni_verso", "selfie", "photo_4x4"}

	cas := []struct {
		produit organisation.CodeProduit
		enPlus  []string
	}{
		{organisation.ProduitEAV, nil},
		{organisation.ProduitEAT, nil},
		{organisation.ProduitEAP, nil},
		{organisation.ProduitCC, nil},
		{organisation.ProduitCS, nil},
		{organisation.ProduitCA, []string{
			"recepisse", "statuts", "pv_election", "pv_signataires",
		}},
		{organisation.ProduitCE, []string{
			"carte_contribuable", "attestation_non_redevance",
			"registre_commerce", "statuts_societe", "pouvoir_dirigeants",
		}},
	}

	for _, c := range cas {
		t.Run(string(c.produit), func(t *testing.T) {
			obtenus := documentsRequis(c.produit, 0)
			index := make(map[string]bool, len(obtenus))
			for _, d := range obtenus {
				index[d] = true
			}

			for _, attendu := range commun {
				if !index[attendu] {
					t.Errorf("pièce commune %q absente", attendu)
				}
			}
			for _, attendu := range c.enPlus {
				if !index[attendu] {
					t.Errorf("pièce spécifique %q absente", attendu)
				}
			}

			if len(obtenus) != len(commun)+len(c.enPlus) {
				t.Errorf("%d pièces demandées, %d attendues", len(obtenus), len(commun)+len(c.enPlus))
			}
		})
	}
}

func TestAucunDoublonDansLesPieces(t *testing.T) {
	// Un doublon créerait deux lignes à valider pour la même pièce.
	for _, produit := range []organisation.CodeProduit{
		organisation.ProduitEAV, organisation.ProduitCA, organisation.ProduitCE,
	} {
		vus := make(map[string]bool)
		for _, d := range documentsRequis(produit, 0) {
			if vus[d] {
				t.Errorf("%s : la pièce %q apparaît deux fois", produit, d)
			}
			vus[d] = true
		}
	}
}

func TestAssociationEtEntrepriseSontDistinctes(t *testing.T) {
	// Une association fournit ses statuts et PV ; une entreprise son registre
	// de commerce et sa carte de contribuable. Les confondre bloquerait
	// l'ouverture sur une pièce impossible à produire.
	association := strings.Join(documentsRequis(organisation.ProduitCA, 0), ",")
	entreprise := strings.Join(documentsRequis(organisation.ProduitCE, 0), ",")

	if strings.Contains(association, "registre_commerce") {
		t.Error("une association n'a pas de registre de commerce")
	}
	if strings.Contains(entreprise, "pv_election") {
		t.Error("une entreprise n'élit pas de bureau")
	}
}

// ─── Solde disponible ────────────────────────────────────────────────────────

func TestSoldeDisponibleRetrancheLeMinimum(t *testing.T) {
	// Le minimum contractuel n'est jamais retirable : c'est ce qui maintient le
	// compte ouvert.
	cas := []struct {
		produit organisation.CodeProduit
		solde   int64
		attendu int64
	}{
		{organisation.ProduitEAV, 100_000, 95_000}, // minimum 5 000
		{organisation.ProduitCC, 5_000, 5_000},     // aucun minimum sur le chèque
		{organisation.ProduitEAT, 5_000, 0},        // pile au minimum
		{organisation.ProduitCA, 50_000, 40_000},   // minimum 10 000
		{organisation.ProduitCE, 20_000, 15_000},   // minimum 5 000
	}

	for _, c := range cas {
		compte := CompteBancaire{Type: c.produit, Solde: c.solde}
		if obtenu := compte.SoldeDisponible(); obtenu != c.attendu {
			t.Errorf("%s avec %d : disponible = %d, attendu %d",
				c.produit, c.solde, obtenu, c.attendu)
		}
	}
}

func TestSoldeDisponibleJamaisNegatif(t *testing.T) {
	// Un compte tombé sous son minimum ne doit pas afficher un disponible
	// négatif : l'interface proposerait un retrait de montant absurde.
	compte := CompteBancaire{Type: organisation.ProduitEAV, Solde: 1_000}
	if obtenu := compte.SoldeDisponible(); obtenu != 0 {
		t.Errorf("disponible = %d sur un solde inférieur au minimum, attendu 0", obtenu)
	}

	vide := CompteBancaire{Type: organisation.ProduitCC, Solde: 0}
	if obtenu := vide.SoldeDisponible(); obtenu != 0 {
		t.Errorf("disponible = %d sur un compte vide, attendu 0", obtenu)
	}
}

// ─── Formatage ───────────────────────────────────────────────────────────────

func TestFormaterFcfa(t *testing.T) {
	// Ces montants apparaissent dans les messages lus par les agents : une
	// erreur de séparateur rend un solde illisible.
	cas := []struct {
		montant int64
		attendu string
	}{
		{0, "0 FCFA"},
		{500, "500 FCFA"},
		{8_900, "8 900 FCFA"},
		{500_000, "500 000 FCFA"},
		{1_000_000, "1 000 000 FCFA"},
		{10_000_000, "10 000 000 FCFA"},
		{-5_000, "-5 000 FCFA"},
	}

	for _, c := range cas {
		if obtenu := formaterFcfa(c.montant); obtenu != c.attendu {
			t.Errorf("formaterFcfa(%d) = %q, attendu %q", c.montant, obtenu, c.attendu)
		}
	}
}

// ─── Champs optionnels ───────────────────────────────────────────────────────

func TestOptionnel(t *testing.T) {
	// Une chaîne vide doit devenir NULL en base, pas une chaîne vide : sinon
	// les contrôles « email renseigné ? » donnent un faux positif.
	if optionnel("") != nil {
		t.Error("une chaîne vide devrait donner nil")
	}
	if optionnel("   ") != nil {
		t.Error("une chaîne d'espaces devrait donner nil")
	}

	valeur := optionnel("Bafoussam")
	if valeur == nil || *valeur != "Bafoussam" {
		t.Error("une valeur renseignée doit être conservée telle quelle")
	}
}

// ─── Pièces par signataire ───────────────────────────────────────────────────

func TestDocumentsRequisParSignataire(t *testing.T) {
	// Association et entreprise exigent une photo 4x4 et une CNI recto-verso
	// pour chaque signataire : trois pièces par personne, numérotées, sans quoi
	// le guichet ne saurait pas laquelle manque.
	for _, produit := range []organisation.CodeProduit{organisation.ProduitCA, organisation.ProduitCE} {
		docs := documentsRequis(produit, 3)

		for i := 1; i <= 3; i++ {
			for _, suffixe := range []string{"photo_4x4", "cni_recto", "cni_verso"} {
				attendu := fmt.Sprintf("signataire%d_%s", i, suffixe)
				if !contient(docs, attendu) {
					t.Errorf("%s : pièce %q absente", produit, attendu)
				}
			}
		}
	}
}

func TestDocumentsRequisSansSignataire(t *testing.T) {
	// Les comptes individuels n'ont pas de signataires : aucune pièce numérotée
	// ne doit apparaître, même si un nombre est transmis par erreur.
	docs := documentsRequis(organisation.ProduitEAV, 4)
	for _, d := range docs {
		if strings.HasPrefix(d, "signataire") {
			t.Errorf("compte individuel : pièce de signataire inattendue %q", d)
		}
	}
}

func TestPiecesSignatairesBornees(t *testing.T) {
	// Au-delà du maximum, on plafonne plutôt que de créer des centaines de
	// lignes de pièces à partir d'une faute de frappe.
	if p := piecesSignataires(0); p != nil {
		t.Errorf("zéro signataire devrait ne produire aucune pièce, obtenu %d", len(p))
	}
	if p := piecesSignataires(NombreSignatairesMax + 5); len(p) != NombreSignatairesMax*3 {
		t.Errorf("plafond non respecté : %d pièces", len(p))
	}
}

func contient(liste []string, valeur string) bool {
	for _, v := range liste {
		if v == valeur {
			return true
		}
	}
	return false
}
