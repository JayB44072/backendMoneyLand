package main

import (
	"testing"
	"time"

	"github.com/moneyland/mymofi/shared/organisation"
)

// Le calcul d'échéancier engage l'établissement devant le client : une erreur
// d'un franc répétée sur des milliers de dossiers devient une erreur comptable.

func TestPlanSommeDesEcheancesEgaleTotal(t *testing.T) {
	// Propriété la plus importante : ce que le client paiera, échéance par
	// échéance, doit correspondre exactement à ce qu'on lui annonce.
	cas := []struct {
		nom     string
		montant int64
		taux    float64
		duree   int
	}{
		{"petit crédit court", 50_000, 20, 3},
		{"crédit commercial", 800_000, 18, 12},
		{"agropastoral 2 ans", 2_500_000, 15, 24},
		{"immobilier long", 10_000_000, 10, 120},
		{"montant non divisible", 100_001, 18, 7},
		{"une seule échéance", 250_000, 15, 1},
		{"montant minuscule", 1_000, 20, 12},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			plan := CalculerPlan(c.montant, c.taux, c.duree, time.Now())

			var somme int64
			for _, e := range plan.Echeances {
				somme += e.Total
			}

			if somme != plan.TotalARembourser {
				t.Errorf("somme des échéances = %d, total annoncé = %d (écart %d)",
					somme, plan.TotalARembourser, somme-plan.TotalARembourser)
			}
		})
	}
}

func TestPlanCapitalIntegralementRembourse(t *testing.T) {
	// Le capital prêté doit être intégralement récupéré, ni plus ni moins.
	cas := []struct {
		montant int64
		duree   int
	}{
		{50_000, 3}, {800_000, 12}, {100_001, 7}, {999_999, 13}, {1, 1},
	}

	for _, c := range cas {
		plan := CalculerPlan(c.montant, 18, c.duree, time.Now())

		var capital int64
		for _, e := range plan.Echeances {
			capital += e.Capital
		}

		if capital != c.montant {
			t.Errorf("montant %d sur %d mois : capital remboursé = %d",
				c.montant, c.duree, capital)
		}
	}
}

func TestPlanNombreEcheances(t *testing.T) {
	for _, duree := range []int{1, 3, 6, 12, 24, 60, 120} {
		plan := CalculerPlan(500_000, 15, duree, time.Now())
		if len(plan.Echeances) != duree {
			t.Errorf("durée %d mois : %d échéances générées", duree, len(plan.Echeances))
		}
	}
}

func TestPlanInteretsDecroissants(t *testing.T) {
	// L'intérêt porte sur le capital restant dû : il doit décroître.
	plan := CalculerPlan(1_200_000, 18, 12, time.Now())

	for i := 1; i < len(plan.Echeances); i++ {
		if plan.Echeances[i].Interet > plan.Echeances[i-1].Interet {
			t.Errorf("échéance %d : intérêt %d supérieur au précédent %d",
				i+1, plan.Echeances[i].Interet, plan.Echeances[i-1].Interet)
		}
	}
}

func TestPlanDureeInvalideNeCassePas(t *testing.T) {
	// Une durée nulle ou négative ne doit pas provoquer de division par zéro
	// ni de boucle infinie : on retombe sur une échéance unique.
	for _, duree := range []int{0, -1, -100} {
		plan := CalculerPlan(100_000, 15, duree, time.Now())
		if len(plan.Echeances) != 1 {
			t.Errorf("durée %d : %d échéances au lieu de 1", duree, len(plan.Echeances))
		}
		if plan.TotalARembourser < 100_000 {
			t.Errorf("durée %d : total %d inférieur au capital", duree, plan.TotalARembourser)
		}
	}
}

func TestPlanTotalSuperieurAuCapital(t *testing.T) {
	// Avec un taux positif, l'établissement ne peut pas rembourser moins que
	// ce qu'il a prêté.
	plan := CalculerPlan(500_000, 15, 12, time.Now())
	if plan.TotalARembourser <= 500_000 {
		t.Errorf("total %d n'excède pas le capital 500000", plan.TotalARembourser)
	}
	if plan.TotalInterets <= 0 {
		t.Errorf("intérêts nuls avec un taux de 15%%")
	}
}

func TestPlanTauxZero(t *testing.T) {
	// Un prêt sans intérêt reste possible : le total égale le capital.
	plan := CalculerPlan(600_000, 0, 12, time.Now())
	if plan.TotalARembourser != 600_000 {
		t.Errorf("taux 0 : total = %d au lieu de 600000", plan.TotalARembourser)
	}
	if plan.TotalInterets != 0 {
		t.Errorf("taux 0 : intérêts = %d au lieu de 0", plan.TotalInterets)
	}
}

func TestPlanDatesEcheancesCroissantes(t *testing.T) {
	debut := time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)
	plan := CalculerPlan(500_000, 15, 12, debut)

	for i := 1; i < len(plan.Echeances); i++ {
		if plan.Echeances[i].Date <= plan.Echeances[i-1].Date {
			t.Errorf("échéance %d datée %s, précédente %s",
				i+1, plan.Echeances[i].Date, plan.Echeances[i-1].Date)
		}
	}
}

// ─── Orientation vers le bon comité ──────────────────────────────────────────

func TestComiteCompetent(t *testing.T) {
	seuil := organisation.SeuilCreditComiteGeneralDefaut

	cas := []struct {
		montant int64
		attendu organisation.Comite
	}{
		{1, organisation.ComiteAgence},
		{500_000, organisation.ComiteAgence},
		{seuil, organisation.ComiteAgence},          // pile au seuil : agence
		{seuil + 1, organisation.ComiteGeneral},     // juste au-dessus : général
		{10_000_000, organisation.ComiteGeneral},
	}

	for _, c := range cas {
		if obtenu := organisation.ComiteCompetent(c.montant, seuil); obtenu != c.attendu {
			t.Errorf("montant %d : comité %s au lieu de %s", c.montant, obtenu, c.attendu)
		}
	}
}

func TestStatutInitialSuitLeComite(t *testing.T) {
	if statutInitial(organisation.ComiteGeneral) != DemandeEnComiteGeneral {
		t.Error("un dossier du comité général doit démarrer en_comite_general")
	}
	if statutInitial(organisation.ComiteAgence) != DemandeEnComiteAgence {
		t.Error("un dossier du comité d'agence doit démarrer en_comite_agence")
	}
}

// ─── Dépouillement des votes ─────────────────────────────────────────────────

func TestDepouillementQuorum(t *testing.T) {
	cas := []struct {
		nom      string
		votes    []VoteComite
		statue   bool
		accordee bool
	}{
		{
			"un seul vote ne suffit pas",
			[]VoteComite{{Vote: VotePour}},
			false, false,
		},
		{
			"deux pour : accordé",
			[]VoteComite{{Vote: VotePour}, {Vote: VotePour}},
			true, true,
		},
		{
			"deux contre : refusé",
			[]VoteComite{{Vote: VoteContre}, {Vote: VoteContre}},
			true, false,
		},
		{
			"majorité pour",
			[]VoteComite{{Vote: VotePour}, {Vote: VotePour}, {Vote: VoteContre}},
			true, true,
		},
		{
			"égalité : refusé, le doute profite à l'établissement",
			[]VoteComite{{Vote: VotePour}, {Vote: VoteContre}},
			true, false,
		},
		{
			"abstentions seules : pas de décision",
			[]VoteComite{{Vote: VoteAbstention}, {Vote: VoteAbstention}},
			false, false,
		},
		{
			"une abstention ne renverse pas la majorité",
			[]VoteComite{{Vote: VotePour}, {Vote: VotePour}, {Vote: VoteAbstention}},
			true, true,
		},
		{
			"aucun vote",
			nil,
			false, false,
		},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			accordee, statue := depouiller(c.votes).Tranchee()
			if statue != c.statue {
				t.Errorf("statue = %v, attendu %v", statue, c.statue)
			}
			if statue && accordee != c.accordee {
				t.Errorf("accordée = %v, attendu %v", accordee, c.accordee)
			}
		})
	}
}

// ─── Taux ────────────────────────────────────────────────────────────────────

func TestTousLesTypesOntUnTaux(t *testing.T) {
	// Un type sans taux tomberait silencieusement sur la valeur par défaut :
	// le client paierait un taux qui n'a pas été décidé pour son produit.
	for _, tc := range organisation.TypesCredit {
		if _, ok := TauxParType[tc]; !ok {
			t.Errorf("aucun taux défini pour le crédit %s", tc)
		}
	}
}

func TestTauxTousPositifsEtPlausibles(t *testing.T) {
	for typeCredit, taux := range TauxParType {
		if taux <= 0 {
			t.Errorf("%s : taux %v nul ou négatif", typeCredit, taux)
		}
		// Au-delà de 30 % annuel, on sort de ce que pratique une microfinance.
		if taux > 30 {
			t.Errorf("%s : taux %v anormalement élevé", typeCredit, taux)
		}
	}
}

func TestTousLesTypesOntUnPlafond(t *testing.T) {
	for _, tc := range organisation.TypesCredit {
		plafond, ok := organisation.PlafondCredit[tc]
		if !ok {
			t.Errorf("aucun plafond défini pour le crédit %s", tc)
			continue
		}
		if plafond <= 0 {
			t.Errorf("%s : plafond %d invalide", tc, plafond)
		}
	}
}

// ─── Arrondi ─────────────────────────────────────────────────────────────────

func TestArrondiSuperieur(t *testing.T) {
	// L'arrondi se fait au franc supérieur : l'établissement ne perd jamais de
	// fraction, et le client ne paie jamais plus d'un franc de trop par ligne.
	cas := []struct {
		entree  float64
		attendu int64
	}{
		{0, 0}, {0.1, 1}, {0.9, 1}, {1, 1}, {1.0001, 2}, {1499.5, 1500}, {2500, 2500},
	}

	for _, c := range cas {
		if obtenu := arrondiSup(c.entree); obtenu != c.attendu {
			t.Errorf("arrondiSup(%v) = %d, attendu %d", c.entree, obtenu, c.attendu)
		}
	}
}

// ─── Bornes ──────────────────────────────────────────────────────────────────

func TestPlanGrandsMontantsSansDebordement(t *testing.T) {
	// Le plafond immobilier est de 10 millions ; on vérifie qu'un ordre de
	// grandeur au-dessus ne fait pas déborder l'int64.
	plan := CalculerPlan(100_000_000, 20, 120, time.Now())

	if plan.TotalARembourser <= 0 {
		t.Errorf("total négatif ou nul : %d — débordement probable", plan.TotalARembourser)
	}

	var somme int64
	for _, e := range plan.Echeances {
		if e.Total <= 0 {
			t.Errorf("échéance %d de montant %d", e.Numero, e.Total)
		}
		somme += e.Total
	}
	if somme != plan.TotalARembourser {
		t.Errorf("somme %d != total %d", somme, plan.TotalARembourser)
	}
}
