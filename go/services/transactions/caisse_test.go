package main

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

// L'arrêté de caisse est le moment où l'on constate qu'il manque de l'argent —
// ou qu'il y en a trop. Le calcul doit être exact et ne jamais absorber
// silencieusement une différence.

func sessionTest(fond, encaisse, decaisse int64) SessionCaisse {
	return SessionCaisse{
		ID:            uuid.New(),
		FondDeCaisse:  fond,
		TotalEncaisse: encaisse,
		TotalDecaisse: decaisse,
		OuverteLe:     time.Now(),
	}
}

func TestSoldeTheorique(t *testing.T) {
	cas := []struct {
		nom      string
		fond     int64
		encaisse int64
		decaisse int64
		attendu  int64
	}{
		{"journée sans mouvement", 50_000, 0, 0, 50_000},
		{"dépôts seuls", 50_000, 120_000, 0, 170_000},
		{"retraits seuls", 200_000, 0, 75_000, 125_000},
		{"journée mixte", 50_000, 340_000, 180_000, 210_000},
		{"caisse vidée", 50_000, 10_000, 60_000, 0},
		{"fond nul", 0, 25_000, 5_000, 20_000},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			s := sessionTest(c.fond, c.encaisse, c.decaisse)
			if obtenu := s.SoldeTheorique(); obtenu != c.attendu {
				t.Errorf("solde théorique = %d, attendu %d", obtenu, c.attendu)
			}
		})
	}
}

func TestEcartCalcule(t *testing.T) {
	// Convention : positif = excédent, négatif = manquant. L'inverser ferait
	// prendre un vol pour un trop-perçu.
	s := sessionTest(50_000, 200_000, 80_000) // théorique = 170 000

	cas := []struct {
		nom     string
		compte  int64
		attendu int64
	}{
		{"comptage exact", 170_000, 0},
		{"manquant de 5 000", 165_000, -5_000},
		{"excédent de 2 000", 172_000, 2_000},
		{"caisse vide", 0, -170_000},
		{"manquant d'un franc", 169_999, -1},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			if obtenu := s.EcartCalcule(c.compte); obtenu != c.attendu {
				t.Errorf("écart = %d, attendu %d", obtenu, c.attendu)
			}
		})
	}
}

func TestEcartUnFrancEstSignale(t *testing.T) {
	// La tolérance est nulle : dans une microfinance qui manie des coupures de
	// 500 FCFA, un écart d'un franc trahit une erreur de saisie ou de comptage.
	// L'accepter laisserait passer les erreurs systématiques.
	s := sessionTest(10_000, 5_000, 0)
	ecart := s.EcartCalcule(14_999)

	if abs64(ecart) <= EcartTolere {
		t.Errorf("un écart de %d FCFA devrait exiger une justification", ecart)
	}
}

func TestLibelleEcart(t *testing.T) {
	if libelleEcart(5_000) != "excédent" {
		t.Error("un écart positif est un excédent")
	}
	if libelleEcart(-5_000) != "manquant" {
		t.Error("un écart négatif est un manquant")
	}
}

func TestAbs64(t *testing.T) {
	cas := []struct{ entree, attendu int64 }{
		{0, 0}, {5, 5}, {-5, 5}, {-1_000_000, 1_000_000},
	}
	for _, c := range cas {
		if obtenu := abs64(c.entree); obtenu != c.attendu {
			t.Errorf("abs64(%d) = %d, attendu %d", c.entree, obtenu, c.attendu)
		}
	}
}

func TestPluriel(t *testing.T) {
	// Un message d'erreur mal accordé décrédibilise l'application auprès de
	// l'agent qui le lit dix fois par jour.
	cas := []struct {
		n       int
		mot     string
		attendu string
	}{
		{1, "retrait", "1 retrait"},
		{2, "retrait", "2 retraits"},
		{0, "retrait", "0 retrait"},
	}
	for _, c := range cas {
		if obtenu := pluriel(c.n, c.mot); obtenu != c.attendu {
			t.Errorf("pluriel(%d, %q) = %q, attendu %q", c.n, c.mot, obtenu, c.attendu)
		}
	}
}

func TestSoldeTheoriqueApresSequenceReelle(t *testing.T) {
	// Journée type d'une caissière : le théorique doit suivre chaque mouvement.
	s := sessionTest(50_000, 0, 0)

	mouvements := []struct {
		depot   bool
		montant int64
	}{
		{true, 25_000}, {true, 100_000}, {false, 40_000},
		{true, 15_000}, {false, 120_000}, {true, 8_000},
	}

	var encaisse, decaisse int64
	for _, m := range mouvements {
		if m.depot {
			encaisse += m.montant
		} else {
			decaisse += m.montant
		}
	}
	s.TotalEncaisse = encaisse
	s.TotalDecaisse = decaisse

	// 50 000 + 148 000 − 160 000 = 38 000
	if obtenu := s.SoldeTheorique(); obtenu != 38_000 {
		t.Errorf("solde théorique = %d, attendu 38000", obtenu)
	}

	// Une caissière qui compte exactement ce montant n'a aucun écart.
	if ecart := s.EcartCalcule(38_000); ecart != 0 {
		t.Errorf("comptage exact devrait donner un écart nul, obtenu %d", ecart)
	}
}

func TestStatutsSessionDistincts(t *testing.T) {
	// Confondre ces états permettrait de valider une caisse encore ouverte.
	statuts := map[StatutSession]bool{
		SessionOuverte: true, SessionArretee: true, SessionValidee: true,
	}
	if len(statuts) != 3 {
		t.Error("les trois statuts de session ne sont pas distincts")
	}
}
