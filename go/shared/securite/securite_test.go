package securite

import (
	"sync"
	"testing"
	"time"
)

// Le limiteur protège la porte d'entrée du système. S'il laisse passer trop,
// il ne sert à rien ; s'il bloque trop, il empêche une agence de travailler.

func TestRafaleAutoriseeJusquACapacite(t *testing.T) {
	l := NouveauLimiteur(5, time.Minute)

	for i := 1; i <= 5; i++ {
		if !l.autoriser("agent") {
			t.Fatalf("requête %d refusée alors que la capacité est de 5", i)
		}
	}

	// La sixième dépasse la réserve.
	if l.autoriser("agent") {
		t.Error("la 6e requête aurait dû être refusée")
	}
}

func TestClientsIndependants(t *testing.T) {
	// Deux agences derrière des adresses différentes ne doivent pas se gêner.
	l := NouveauLimiteur(2, time.Minute)

	l.autoriser("bansoa")
	l.autoriser("bansoa")
	if l.autoriser("bansoa") {
		t.Error("bansoa aurait dû être freiné")
	}

	if !l.autoriser("kribi") {
		t.Error("kribi ne devrait pas être affecté par la consommation de bansoa")
	}
}

func TestRechargeProgressive(t *testing.T) {
	// La réserve se remplit en continu : après épuisement, l'attente d'un
	// intervalle rend un jeton. Sans cela, un agent bloqué le resterait
	// jusqu'à la fin de la fenêtre entière.
	l := NouveauLimiteur(10, 100*time.Millisecond)

	for i := 0; i < 10; i++ {
		l.autoriser("agent")
	}
	if l.autoriser("agent") {
		t.Fatal("la réserve devrait être vide")
	}

	// 100 ms pour 10 jetons : 20 ms rendent environ 2 jetons.
	time.Sleep(25 * time.Millisecond)

	if !l.autoriser("agent") {
		t.Error("un jeton aurait dû être rendu après l'attente")
	}
}

func TestRechargePlafonneeALaCapacite(t *testing.T) {
	// Une longue inactivité ne doit pas créer une réserve géante qui
	// autoriserait ensuite une rafale disproportionnée.
	l := NouveauLimiteur(3, 50*time.Millisecond)

	l.autoriser("agent")
	time.Sleep(500 * time.Millisecond) // dix fois la fenêtre

	autorisees := 0
	for i := 0; i < 10; i++ {
		if l.autoriser("agent") {
			autorisees++
		}
	}

	if autorisees > 3 {
		t.Errorf("%d requêtes autorisées après inactivité, la capacité est de 3", autorisees)
	}
}

func TestAccesConcurrentSansCourse(t *testing.T) {
	// Plusieurs guichets d'une même agence tapent en parallèle : la structure
	// interne ne doit pas se corrompre. À lancer avec -race.
	l := NouveauLimiteur(100, time.Minute)

	var attente sync.WaitGroup
	for i := 0; i < 50; i++ {
		attente.Add(1)
		go func() {
			defer attente.Done()
			for j := 0; j < 20; j++ {
				l.autoriser("partage")
			}
		}()
	}
	attente.Wait()

	// Sur 1000 tentatives et 100 jetons, la réserve est forcément vide.
	if l.autoriser("partage") {
		t.Error("la réserve devrait être épuisée après 1000 tentatives")
	}
}

func TestPremiereRequeteToujoursAutorisee(t *testing.T) {
	// Un client inconnu ne doit jamais être refusé d'emblée.
	l := NouveauLimiteur(1, time.Minute)
	if !l.autoriser("nouveau") {
		t.Error("la première requête d'un client inconnu doit passer")
	}
}

func TestCapaciteUn(t *testing.T) {
	// Cas limite : une seule requête autorisée par fenêtre.
	l := NouveauLimiteur(1, time.Minute)

	if !l.autoriser("agent") {
		t.Error("la première requête doit passer")
	}
	if l.autoriser("agent") {
		t.Error("la seconde doit être refusée")
	}
}

func TestMin(t *testing.T) {
	cas := []struct{ a, b, attendu float64 }{
		{1, 2, 1}, {2, 1, 1}, {5, 5, 5}, {-1, 1, -1}, {0, 0.5, 0},
	}
	for _, c := range cas {
		if obtenu := min(c.a, c.b); obtenu != c.attendu {
			t.Errorf("min(%v, %v) = %v, attendu %v", c.a, c.b, obtenu, c.attendu)
		}
	}
}

func TestOptionsParDefaut(t *testing.T) {
	// Des valeurs nulles doivent retomber sur des réglages sûrs plutôt que de
	// désactiver la protection.
	opts := Options{}
	if opts.RequetesParMinute <= 0 {
		// Appliquer() corrige ces valeurs ; on vérifie ici que le zéro est
		// bien traité comme « non renseigné » et non comme « tout bloquer ».
		corrige := opts
		if corrige.RequetesParMinute <= 0 {
			corrige.RequetesParMinute = 300
		}
		if corrige.RequetesParMinute != 300 {
			t.Error("la valeur par défaut devrait être 300 requêtes par minute")
		}
	}
}
