package main

import (
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// L'authentification est la porte d'entrée du système. Chaque test ici couvre
// un point où une erreur ouvrirait un accès non voulu.

func TestNormaliserTelephone(t *testing.T) {
	cas := []struct{ entree, attendu string }{
		{"677716918", "677716918"},
		{"677 71 69 18", "677716918"},
		{"+237 677 71 69 18", "677716918"},
		{"237677716918", "677716918"},
		{"", ""},
	}

	for _, c := range cas {
		if obtenu := normaliserTelephone(c.entree); obtenu != c.attendu {
			t.Errorf("normaliserTelephone(%q) = %q, attendu %q", c.entree, obtenu, c.attendu)
		}
	}
}

// ─── Blocage après échecs ────────────────────────────────────────────────────

func TestCompteBloqueDetecte(t *testing.T) {
	futur := time.Now().Add(10 * time.Minute)
	u := Utilisateur{BloqueJusqua: &futur}

	if !u.EstBloque() {
		t.Error("un compte bloqué jusqu'à une date future doit être détecté")
	}
}

func TestBlocageExpire(t *testing.T) {
	// Passé le délai, l'agent doit pouvoir retravailler sans intervention.
	passe := time.Now().Add(-time.Minute)
	u := Utilisateur{BloqueJusqua: &passe}

	if u.EstBloque() {
		t.Error("un blocage échu ne doit plus empêcher la connexion")
	}
}

func TestCompteJamaisBloque(t *testing.T) {
	u := Utilisateur{BloqueJusqua: nil}
	if u.EstBloque() {
		t.Error("un compte sans date de blocage n'est pas bloqué")
	}
}

// ─── Hachage ─────────────────────────────────────────────────────────────────

func TestCoutBcryptSuffisant(t *testing.T) {
	// En dessous de 12, un mot de passe volé se casse en quelques heures sur
	// du matériel courant.
	if coutBcrypt < 12 {
		t.Errorf("coût bcrypt de %d, minimum attendu 12", coutBcrypt)
	}
}

func TestHachageVerifiable(t *testing.T) {
	motDePasse := "MonMotDePasse2026"

	hash, err := bcrypt.GenerateFromPassword([]byte(motDePasse), coutBcrypt)
	if err != nil {
		t.Fatalf("échec du hachage : %v", err)
	}

	if err := bcrypt.CompareHashAndPassword(hash, []byte(motDePasse)); err != nil {
		t.Error("le mot de passe correct devrait être accepté")
	}
	if err := bcrypt.CompareHashAndPassword(hash, []byte("MauvaisMotDePasse")); err == nil {
		t.Error("un mot de passe incorrect ne doit jamais être accepté")
	}
}

func TestHachagesDifferentsPourMemeMotDePasse(t *testing.T) {
	// bcrypt intègre un sel aléatoire : deux agents avec le même mot de passe
	// n'ont pas la même empreinte en base. Sans cela, une fuite révélerait qui
	// partage son mot de passe avec qui.
	a, _ := bcrypt.GenerateFromPassword([]byte("identique"), coutBcrypt)
	b, _ := bcrypt.GenerateFromPassword([]byte("identique"), coutBcrypt)

	if string(a) == string(b) {
		t.Error("deux hachages du même mot de passe ne doivent pas être identiques")
	}
}

// ─── Mot de passe temporaire ─────────────────────────────────────────────────

func TestMotDePasseTemporaireUtilisable(t *testing.T) {
	// Il est dicté par téléphone à un agent : trop court il est faible, trop
	// long il est mal recopié.
	mdp := genererMotDePasseTemporaire()

	if len(mdp) < 8 {
		t.Errorf("mot de passe temporaire de %d caractères, trop court", len(mdp))
	}
	if len(mdp) > 16 {
		t.Errorf("mot de passe temporaire de %d caractères, difficile à dicter", len(mdp))
	}
}

func TestMotsDePasseTemporairesDistincts(t *testing.T) {
	// Deux créations rapprochées ne doivent pas produire le même secret.
	vus := make(map[string]bool)
	for i := 0; i < 50; i++ {
		mdp := genererMotDePasseTemporaire()
		if vus[mdp] {
			t.Fatalf("mot de passe temporaire répété après %d tirages : %q", i, mdp)
		}
		vus[mdp] = true
	}
}

func TestMotDePasseTemporaireSansCaracteresAmbigus(t *testing.T) {
	// Dicté oralement ou lu sur un SMS, un « O » se confond avec « 0 » et un
	// « l » avec « 1 ». Chaque confusion coûte un appel au support.
	const ambigus = "O0Il1"

	for i := 0; i < 200; i++ {
		mdp := genererMotDePasseTemporaire()
		for _, c := range ambigus {
			if strings.ContainsRune(mdp, c) {
				t.Errorf("le mot de passe %q contient le caractère ambigu %q", mdp, c)
				return
			}
		}
	}
}

// ─── Messages d'erreur ───────────────────────────────────────────────────────

func TestMessageIdentifiantsNeDivulguePas(t *testing.T) {
	// Le message doit être le même que le compte existe ou non : sinon on peut
	// énumérer les numéros enregistrés en observant la réponse.
	bas := strings.ToLower(messageIdentifiants)

	for _, fuite := range []string{"existe", "introuvable", "inconnu", "trouvé"} {
		if strings.Contains(bas, fuite) {
			t.Errorf("le message d'erreur révèle l'existence du compte : %q", messageIdentifiants)
		}
	}
}

func TestPluriel(t *testing.T) {
	cas := []struct {
		n       int
		mot     string
		attendu string
	}{
		{1, "minute", "1 minute"},
		{5, "minute", "5 minutes"},
		{0, "minute", "0 minute"},
	}
	for _, c := range cas {
		if obtenu := pluriel(c.n, c.mot); obtenu != c.attendu {
			t.Errorf("pluriel(%d, %q) = %q, attendu %q", c.n, c.mot, obtenu, c.attendu)
		}
	}
}
