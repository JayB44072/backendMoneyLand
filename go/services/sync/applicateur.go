package main

import (
	"encoding/json"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/moneyland/mymofi/shared/audit"
)

// Applicateur reporte dans les tables métier du siège les opérations reçues
// des agences.
//
// C'est le maillon qui referme la boucle de consolidation. La réception et
// l'application sont volontairement séparées : une charge malformée venue
// d'une agence doit échouer seule, sans bloquer la file ni faire échouer la
// requête HTTP de l'agence qui l'a poussée.
//
// Ne tourne qu'au siège. Une agence n'a rien à appliquer : ses écritures sont
// déjà dans ses propres tables.
type Applicateur struct {
	db           *gorm.DB
	agenceLocale string
	estSiege     bool
}

// Cadence d'application. Plus rapide que la poussée : le travail est local,
// il n'y a pas de réseau à attendre.
const (
	intervalleApplication = 15 * time.Second
	lotApplication        = 200
	tentativesApplicMax   = 5
)

// tablesAutorisees liste les destinations légitimes.
//
// Le schéma et la table viennent du réseau et finissent dans un identifiant
// SQL, qui ne peut pas être paramétré. Sans cette liste blanche, une agence
// compromise choisirait la table à écrire — y compris hors des schémas métier.
var tablesAutorisees = map[string]bool{
	"auth.utilisateurs":            true,
	"comptes.comptes_bancaires":    true,
	"credits.credits":              true,
	"credits.demandes_credit":      true,
	"credits.echeances":            true,
	"transactions.sessions_caisse": true,
	"transactions.transactions":    true,
}

// Une colonne dérivée d'une charge JSON doit ressembler à une colonne. Second
// verrou après la liste blanche des tables.
var colonneValide = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func NouvelApplicateur(db *gorm.DB, agenceLocale string, estSiege bool) *Applicateur {
	return &Applicateur{db: db, agenceLocale: agenceLocale, estSiege: estSiege}
}

// Demarrer lance la boucle d'application en arrière-plan.
func (a *Applicateur) Demarrer() {
	if !a.estSiege {
		log.Printf("sync: not headquarters, nothing to apply")
		return
	}

	log.Printf("sync: applying incoming operations every %s", intervalleApplication)

	go func() {
		a.vider()

		ticker := time.NewTicker(intervalleApplication)
		defer ticker.Stop()
		for range ticker.C {
			a.vider()
		}
	}()
}

// vider applique les opérations en attente, dans l'ordre chronologique.
//
// L'ordre compte : une mise à jour arrivée après son insertion doit être
// appliquée après elle, sinon le compte serait recréé dans son état initial.
func (a *Applicateur) vider() {
	var lot []audit.QueueSync

	maintenant := time.Now()
	err := a.db.
		Where("statut IN ?", []audit.StatutSync{audit.SyncEnAttente, audit.SyncEchec}).
		// Une opération née ici est déjà dans les tables : seules celles venues
		// d'une autre agence sont à reporter.
		Where("agence_source <> ?", a.agenceLocale).
		Where("tentatives < ?", tentativesApplicMax).
		Where("prochaine_tentative IS NULL OR prochaine_tentative <= ?", maintenant).
		Order("created_at").
		Limit(lotApplication).
		Find(&lot).Error
	if err != nil {
		log.Printf("sync: cannot read inbound queue: %v", err)
		return
	}

	if len(lot) == 0 {
		return
	}

	appliquees := 0
	for _, op := range lot {
		if err := a.appliquer(op); err != nil {
			a.marquerEchec(op, err)
			continue
		}
		a.marquerAppliquee(op)
		appliquees++
	}

	log.Printf("sync: applied %d/%d inbound operations", appliquees, len(lot))
}

// appliquer écrit une opération dans sa table de destination.
//
// L'écriture est idempotente : la même opération rejouée deux fois — cas
// normal quand la réponse à l'agence s'est perdue — laisse la table dans le
// même état.
func (a *Applicateur) appliquer(op audit.QueueSync) error {
	table := op.SchemaCible + "." + op.TableCible
	if !tablesAutorisees[table] {
		return fmt.Errorf("destination refusée: %s", table)
	}

	if op.Operation == audit.OpDelete {
		return a.db.Exec(
			fmt.Sprintf("DELETE FROM %s WHERE id = ?", table),
			op.EnregistrementID,
		).Error
	}

	var champs map[string]any
	if err := json.Unmarshal(op.Payload, &champs); err != nil {
		return fmt.Errorf("charge illisible: %w", err)
	}
	if len(champs) == 0 {
		return fmt.Errorf("charge vide")
	}

	// L'identifiant fait foi côté file, pas côté charge : c'est lui qui porte
	// l'unicité et qui a servi à la déduplication tout au long du trajet.
	champs["id"] = op.EnregistrementID

	parColonne := make(map[string]any, len(champs))
	colonnes := make([]string, 0, len(champs))
	for cle, valeur := range champs {
		colonne := colonneDe(cle)
		if !colonneValide.MatchString(colonne) {
			return fmt.Errorf("colonne refusée: %q", cle)
		}
		parColonne[colonne] = valeurSql(valeur)
		colonnes = append(colonnes, colonne)
	}
	// Ordre stable : l'ordre de parcours d'une map varie à chaque exécution,
	// et des requêtes qui changent de forme à chaque passage sont pénibles à
	// relire dans les journaux.
	sort.Strings(colonnes)

	valeurs := make([]any, 0, len(colonnes))
	for _, colonne := range colonnes {
		valeurs = append(valeurs, parColonne[colonne])
	}

	marques := strings.TrimSuffix(strings.Repeat("?,", len(colonnes)), ",")

	majs := make([]string, 0, len(colonnes))
	for _, colonne := range colonnes {
		if colonne == "id" {
			continue
		}
		majs = append(majs, fmt.Sprintf("%s = EXCLUDED.%s", colonne, colonne))
	}

	requete := fmt.Sprintf(
		"INSERT INTO %s (%s) VALUES (%s) ON CONFLICT (id) DO UPDATE SET %s",
		table, strings.Join(colonnes, ", "), marques, strings.Join(majs, ", "),
	)

	return a.db.Exec(requete, valeurs...).Error
}

func (a *Applicateur) marquerAppliquee(op audit.QueueSync) {
	err := a.db.Model(&audit.QueueSync{}).Where("id = ?", op.ID).Updates(map[string]any{
		"statut": audit.SyncConfirme,
		"erreur": nil,
	}).Error
	if err != nil {
		log.Printf("sync: cannot mark operation %s as applied: %v", op.ID, err)
	}
}

// marquerEchec espace les reprises : 1, 2, 4… minutes, plafonné à une heure.
//
// Au-delà de tentativesApplicMax, l'opération cesse d'être reprise et reste en
// échec avec sa cause : une charge malformée ne se répare pas toute seule, il
// faut un humain.
func (a *Applicateur) marquerEchec(op audit.QueueSync, cause error) {
	tentatives := op.Tentatives + 1

	delai := time.Duration(1<<minInt(tentatives, 6)) * time.Minute
	if delai > time.Hour {
		delai = time.Hour
	}

	err := a.db.Model(&audit.QueueSync{}).Where("id = ?", op.ID).Updates(map[string]any{
		"statut":              audit.SyncEchec,
		"tentatives":          tentatives,
		"prochaine_tentative": time.Now().Add(delai),
		"erreur":              cause.Error(),
	}).Error
	if err != nil {
		log.Printf("sync: cannot mark operation %s as failed: %v", op.ID, err)
	}

	if tentatives >= tentativesApplicMax {
		log.Printf("sync: operation %s from %s abandoned after %d attempts: %v",
			op.ID, op.AgenceSource, tentatives, cause)
	}
}

// ─── Correspondance charge ↔ colonnes ───────────────────────────────────────

// colonneDe traduit une clé JSON en nom de colonne.
//
// Les charges portent les clés des tags `json` des structs — en camelCase —
// alors que GORM dérive les colonnes en snake_case. « numeroCompte » désigne
// donc la colonne « numero_compte ».
func colonneDe(cle string) string {
	var b strings.Builder
	for i, r := range cle {
		if r >= 'A' && r <= 'Z' {
			if i > 0 {
				b.WriteByte('_')
			}
			b.WriteRune(r - 'A' + 'a')
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// valeurSql prépare une valeur issue du JSON pour le pilote SQL.
//
// Les objets et tableaux ne correspondent à aucune colonne scalaire : ils sont
// réencodés en JSON, ce que PostgreSQL accepte pour une colonne jsonb et
// refuse ailleurs — l'opération partira alors en échec avec sa cause, ce qui
// est le comportement voulu.
func valeurSql(valeur any) any {
	switch v := valeur.(type) {
	case map[string]any, []any:
		brut, err := json.Marshal(v)
		if err != nil {
			return nil
		}
		return string(brut)
	default:
		return valeur
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
