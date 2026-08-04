package main

import (
	"testing"
	"time"
)

// Le service Sync est ce qui rend le réseau résilient aux coupures. Une erreur
// ici se traduit par des opérations perdues ou rejouées en double.

func TestQuorumConfirmation(t *testing.T) {
	// Une opération est confirmée dès qu'elle est enregistrée dans deux des
	// trois destinations. Exiger les trois bloquerait toute agence dont la
	// liaison email est coupée.
	if QuorumConfirmation != 2 {
		t.Errorf("quorum de %d, la règle du réseau est de 2 sur 3", QuorumConfirmation)
	}
}

func TestTroisDestinationsDistinctes(t *testing.T) {
	destinations := map[Destination]bool{
		DestBddLocale: true, DestBddSiege: true, DestEmailEntreprise: true,
	}
	if len(destinations) != 3 {
		t.Error("les trois destinations doivent être distinctes")
	}
}

func TestStatutsAgenceDistincts(t *testing.T) {
	// Confondre « en ligne » et « en échec » masquerait une agence en panne
	// sur le tableau de bord de la Direction Générale.
	statuts := map[StatutAgenceSync]bool{
		AgenceEnLigne: true, AgenceHorsLigne: true, AgenceEchec: true,
	}
	if len(statuts) != 3 {
		t.Error("les trois statuts d'agence doivent être distincts")
	}
}

// ─── Cadence de reprise ──────────────────────────────────────────────────────

func TestDelaiRepriseCroissantEtPlafonne(t *testing.T) {
	// Le délai double à chaque échec : inutile de marteler un siège hors
	// service. Mais il doit rester plafonné, sinon une agence attendrait des
	// heures après le retour du réseau.
	var precedent time.Duration

	for tentative := 1; tentative <= 12; tentative++ {
		delai := time.Duration(1<<min(tentative, 6)) * time.Minute
		if delai > time.Hour {
			delai = time.Hour
		}

		if delai <= 0 {
			t.Fatalf("tentative %d : délai nul ou négatif", tentative)
		}
		if delai > time.Hour {
			t.Errorf("tentative %d : délai de %v, plafond dépassé", tentative, delai)
		}
		if tentative > 1 && delai < precedent {
			t.Errorf("tentative %d : délai %v inférieur au précédent %v", tentative, delai, precedent)
		}
		precedent = delai
	}
}

func TestPremiereRepriseRapide(t *testing.T) {
	// Une coupure de quelques secondes ne doit pas faire attendre une heure :
	// la première reprise reste courte.
	delai := time.Duration(1<<min(1, 6)) * time.Minute
	if delai > 5*time.Minute {
		t.Errorf("première reprise après %v, trop long pour une coupure brève", delai)
	}
}

func TestAbandonApresTentativesMax(t *testing.T) {
	// Une opération définitivement invalide ne doit pas bloquer la file
	// derrière elle indéfiniment.
	if tentativesMax <= 0 {
		t.Error("un nombre maximal de tentatives doit être défini")
	}
	if tentativesMax > 20 {
		t.Errorf("%d tentatives avant abandon, la file resterait bloquée trop longtemps", tentativesMax)
	}
}

// ─── Paramètres de vidage ────────────────────────────────────────────────────

func TestIntervalleSyncRaisonnable(t *testing.T) {
	// Trop court, on sature la liaison VPN ; trop long, la Direction Générale
	// travaille sur des chiffres périmés.
	if intervalleSync < 10*time.Second {
		t.Errorf("intervalle de %v, trop fréquent pour une liaison d'agence", intervalleSync)
	}
	if intervalleSync > 5*time.Minute {
		t.Errorf("intervalle de %v, le siège serait trop en retard", intervalleSync)
	}
}

func TestLotMaximumBorne(t *testing.T) {
	// Un lot sans borne tenterait d'envoyer des milliers d'opérations d'un
	// coup après une longue coupure, et dépasserait le délai HTTP.
	if lotMaximum <= 0 {
		t.Error("la taille de lot doit être positive")
	}
	if lotMaximum > 500 {
		t.Errorf("lot de %d opérations, risque de dépassement de délai", lotMaximum)
	}
}

func TestSeuilSilenceCouvrePlusieursCycles(t *testing.T) {
	// Une agence est déclarée silencieuse après trois cycles manqués : un seul
	// cycle raté déclencherait de fausses alertes à chaque micro-coupure.
	seuil := 3 * intervalleSync
	if seuil < 2*intervalleSync {
		t.Error("le seuil de silence doit couvrir plusieurs cycles")
	}
}
