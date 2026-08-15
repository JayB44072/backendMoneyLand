package main

import "testing"

// L'applicateur est le maillon qui reporte au siège les écritures des agences.
// Une erreur ici fausse la vue réseau de la Direction Générale, ou fait écrire
// une agence dans une table qui ne la regarde pas.

func TestColonneDeTraduitLesClesJson(t *testing.T) {
	// Les charges portent les clés des tags `json` (camelCase), les colonnes
	// sont dérivées par GORM (snake_case). Une traduction fausse écrirait dans
	// une colonne inexistante et ferait échouer toute la table.
	cas := map[string]string{
		"id":              "id",
		"clientId":        "client_id",
		"numeroCompte":    "numero_compte",
		"agenceCode":      "agence_code",
		"motifSuspension": "motif_suspension",
		"createdAt":       "created_at",
		"scoreIa":         "score_ia",
		"soldeDisponible": "solde_disponible",
	}

	for cle, attendu := range cas {
		if obtenu := colonneDe(cle); obtenu != attendu {
			t.Errorf("colonneDe(%q) = %q, attendu %q", cle, obtenu, attendu)
		}
	}
}

func TestDestinationsAutoriseesCouvrentLesTablesEnfilees(t *testing.T) {
	// Ces sept tables sont celles que les services déposent réellement dans la
	// file. En oublier une ferait rejeter silencieusement ses opérations : la
	// donnée arriverait au siège sans jamais atteindre la table métier.
	enfilees := []string{
		"auth.utilisateurs",
		"comptes.comptes_bancaires",
		"credits.credits",
		"credits.demandes_credit",
		"credits.echeances",
		"transactions.sessions_caisse",
		"transactions.transactions",
	}

	for _, table := range enfilees {
		if !tablesAutorisees[table] {
			t.Errorf("%s est enfilée par un service mais refusée à l'application", table)
		}
	}
}

func TestDestinationHorsListeEstRefusee(t *testing.T) {
	// Le schéma et la table viennent du réseau et finissent dans un identifiant
	// SQL, qui ne peut pas être paramétré. La liste blanche est le seul rempart.
	interdites := []string{
		"pg_catalog.pg_user",
		"auth.sessions",
		"public.utilisateurs",
		"comptes.comptes_bancaires; DROP TABLE comptes.comptes_bancaires",
	}

	for _, table := range interdites {
		if tablesAutorisees[table] {
			t.Errorf("%s ne devrait pas être une destination autorisée", table)
		}
	}
}

func TestColonneValideRejetteLInjection(t *testing.T) {
	// Second verrou : même dans une table autorisée, les noms de colonnes
	// viennent des clés de la charge, donc du réseau.
	refusees := []string{
		"solde; DROP TABLE x",
		"solde = 0 --",
		"Solde",
		"",
		"1solde",
		"solde)",
	}

	for _, colonne := range refusees {
		if colonneValide.MatchString(colonne) {
			t.Errorf("colonne %q acceptée alors qu'elle devrait être refusée", colonne)
		}
	}

	for _, colonne := range []string{"solde", "numero_compte", "id", "score_ia"} {
		if !colonneValide.MatchString(colonne) {
			t.Errorf("colonne %q refusée alors qu'elle est légitime", colonne)
		}
	}
}

func TestValeurSqlEncodeLesStructuresImbriquees(t *testing.T) {
	// Un objet ne correspond à aucune colonne scalaire : il est réencodé en
	// JSON, ce que PostgreSQL accepte pour une colonne jsonb.
	obtenu, ok := valeurSql(map[string]any{"a": "b"}).(string)
	if !ok || obtenu != `{"a":"b"}` {
		t.Errorf("objet imbriqué mal encodé : %v", obtenu)
	}

	// Les scalaires passent tels quels : les convertir en texte casserait les
	// montants, qui sont des entiers en FCFA.
	if v := valeurSql(float64(50000)); v != float64(50000) {
		t.Errorf("scalaire altéré : %v", v)
	}
}
