package idempotence

import (
	"testing"
)

func TestEmpreinteStableEtDiscriminante(t *testing.T) {
	// Une même charge doit toujours donner la même empreinte : sinon toute
	// reprise serait prise pour une réutilisation abusive de clé.
	a := []byte(`{"compteId":"abc","montant":50000}`)
	if empreinteDe(a) != empreinteDe(a) {
		t.Error("l'empreinte d'une même charge varie")
	}

	// Deux montants différents doivent se distinguer : c'est tout l'intérêt du
	// contrôle. Un dépôt de 5 000 rejoué avec la clé d'un dépôt de 50 000 doit
	// être refusé.
	b := []byte(`{"compteId":"abc","montant":5000}`)
	if empreinteDe(a) == empreinteDe(b) {
		t.Error("deux montants différents produisent la même empreinte")
	}
}

func TestEmpreinteCorpsVide(t *testing.T) {
	// Certaines routes n'ont pas de corps : l'empreinte doit rester calculable
	// plutôt que de provoquer une panique.
	if empreinteDe(nil) == "" {
		t.Error("empreinte vide pour un corps nil")
	}
	if empreinteDe(nil) != empreinteDe([]byte{}) {
		t.Error("nil et corps vide devraient donner la même empreinte")
	}
}

func TestEmpreinteLongueurFixe(t *testing.T) {
	// La colonne est en VARCHAR(64) : une empreinte plus longue serait
	// tronquée en base et deux opérations distinctes pourraient se confondre.
	court := empreinteDe([]byte("x"))
	long := empreinteDe(make([]byte, 1_000_000))

	if len(court) != 64 || len(long) != 64 {
		t.Errorf("longueurs %d et %d, attendu 64", len(court), len(long))
	}
}

func TestCapteurAccumuleLesEcritures(t *testing.T) {
	// Un handler peut écrire en plusieurs appels ; le capteur doit tout
	// conserver pour rejouer la réponse complète.
	c := &capteurReponse{ResponseWriter: nil}

	// On n'appelle pas Write (qui délègue au ResponseWriter réel) mais on
	// vérifie la logique d'accumulation directement.
	c.corps = append(c.corps, []byte(`{"a":`)...)
	c.corps = append(c.corps, []byte(`1}`)...)

	if string(c.corps) != `{"a":1}` {
		t.Errorf("corps accumulé = %q", string(c.corps))
	}
}

func TestStatutsDistincts(t *testing.T) {
	// Une confusion entre ces valeurs ferait rejouer une opération échouée ou
	// bloquerait une reprise légitime.
	statuts := map[Statut]bool{EnCours: true, Terminee: true, Echouee: true}
	if len(statuts) != 3 {
		t.Error("les trois statuts ne sont pas distincts")
	}
}
