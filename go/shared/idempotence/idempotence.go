// Package idempotence garantit qu'une opération financière rejouée ne produit
// qu'un seul effet.
//
// Le problème qu'il résout
//
//	Un agent enregistre un dépôt de 50 000 FCFA. Le serveur l'écrit, puis la
//	connexion tombe avant que la réponse n'arrive. L'application ne sait pas si
//	l'opération a abouti ; elle la rejoue. Sans protection, le client est
//	crédité deux fois.
//
//	Le cas est loin d'être théorique dans le réseau MoneyLand Finances : la file
//	d'attente hors-ligne du mobile et le pousseur du service Sync rejouent tous
//	deux automatiquement les opérations en souffrance.
//
// Le principe
//
//	L'application génère une clé unique par intention d'opération — pas par
//	tentative. Toutes les tentatives d'un même dépôt portent la même clé.
//
//	Le serveur enregistre la clé avant de traiter. Si elle existe déjà :
//	  · l'opération est terminée → il renvoie la réponse d'origine, à
//	    l'identique, sans rien réexécuter ;
//	  · elle est encore en cours → il refuse, le temps que la première finisse.
//
//	C'est la contrainte d'unicité PostgreSQL qui arbitre, pas le code : deux
//	requêtes simultanées portant la même clé ne peuvent pas passer toutes deux.
package idempotence

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/moneyland/mymofi/shared/response"
)

// EnTeteCle est l'en-tête HTTP portant la clé d'idempotence.
const EnTeteCle = "Idempotency-Key"

// DureeRetention borne la fenêtre pendant laquelle une clé est reconnue.
//
// 48 heures couvrent le cas réel le plus long : une agence coupée du réseau
// vendredi soir qui se resynchronise lundi matin. Au-delà, conserver les clés
// ferait grossir la table sans bénéfice.
const DureeRetention = 48 * time.Hour

type Statut string

const (
	// EnCours : une première tentative traite l'opération en ce moment.
	EnCours Statut = "en_cours"
	// Terminee : la réponse est enregistrée et sera rejouée telle quelle.
	Terminee Statut = "terminee"
	// Echouee : l'opération a échoué ; la clé est libérée pour un nouvel essai.
	Echouee Statut = "echouee"
)

// Key enregistre une intention d'opération et son issue.
//
// Les tags `column:` sont explicites et conservent les noms français d'origine :
// le schéma de `sync.cles_idempotence` contient des données réelles, et GORM
// déduirait sinon un nom de colonne anglais qui n'existe pas en base.
type Key struct {
	// Clé fournie par l'application. Combinée à l'utilisateur : deux agents
	// peuvent générer la même chaîne sans interférer.
	Value         string    `gorm:"column:valeur;size:100;primaryKey" json:"valeur"`
	UtilisateurID uuid.UUID `gorm:"type:uuid;primaryKey" json:"utilisateurId"`

	// Chemin et empreinte du corps : une même clé réutilisée pour une autre
	// opération est une erreur d'application, pas une reprise.
	Path      string `gorm:"column:chemin;size:200;not null" json:"chemin"`
	Empreinte string `gorm:"size:64;not null" json:"-"`

	Statut Statut `gorm:"size:20;not null;default:'en_cours';index" json:"statut"`

	// Réponse d'origine, rejouée à l'identique.
	CodeHttp int             `gorm:"not null;default:0" json:"codeHttp"`
	Response json.RawMessage `gorm:"column:reponse;type:jsonb" json:"-"`

	AgenceCode string     `gorm:"size:20;not null" json:"agenceCode"`
	CreatedAt  time.Time  `gorm:"index" json:"createdAt"`
	TermineeLe *time.Time `json:"termineeLe"`
}

func (Key) TableName() string { return "sync.cles_idempotence" }

// Migrer crée la table. Appelé au démarrage de chaque service qui protège des
// écritures.
func Migrer(db *gorm.DB) error {
	return db.AutoMigrate(&Key{})
}

// ─── Middleware ──────────────────────────────────────────────────────────────

// Identite fournit l'utilisateur et l'agence de la requête. Le middleware ne
// dépend pas du paquet jwtauth pour rester utilisable hors contexte HTTP.
type Identite struct {
	UtilisateurID uuid.UUID
	AgenceCode    string
}

// Middleware protège une route d'écriture contre les doubles exécutions.
//
// Sans en-tête de clé, la requête passe sans protection : l'idempotence reste
// facultative pour ne pas casser les appels existants. Les routes qui touchent
// à l'argent devraient toujours en fournir une.
func Middleware(db *gorm.DB, identiteDe func(*gin.Context) Identite) gin.HandlerFunc {
	return func(c *gin.Context) {
		valeur := strings.TrimSpace(c.GetHeader(EnTeteCle))
		if valeur == "" {
			c.Next()
			return
		}

		if len(valeur) > 100 {
			response.Invalide(c, "Clé d'idempotence trop longue", "CLE_INVALIDE")
			c.Abort()
			return
		}

		identite := identiteDe(c)
		if identite.UtilisateurID == uuid.Nil {
			c.Next()
			return
		}

		body := lireCorps(c)
		empreinte := empreinteDe(body)

		cle := Key{
			Value:         valeur,
			UtilisateurID: identite.UtilisateurID,
			Path:          c.Request.URL.Path,
			Empreinte:     empreinte,
			Statut:        EnCours,
			AgenceCode:    identite.AgenceCode,
		}

		// Insertion sans écrasement : si la clé existe, RowsAffected vaut 0 et
		// aucune donnée n'est perdue. C'est PostgreSQL qui tranche la course
		// entre deux tentatives simultanées, pas une lecture suivie d'un test.
		res := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&cle)
		if res.Error != nil {
			response.Interne(c, res.Error, "idempotence/reservation")
			c.Abort()
			return
		}

		if res.RowsAffected == 1 {
			// Première tentative : on traite et on enregistre l'issue.
			traiterEtEnregistrer(c, db, valeur, identite.UtilisateurID)
			return
		}

		// La clé existe déjà : on rejoue ou on refuse.
		rejouer(c, db, valeur, identite.UtilisateurID, empreinte)
	}
}

// traiterEtEnregistrer laisse le handler s'exécuter, puis fige sa réponse.
func traiterEtEnregistrer(c *gin.Context, db *gorm.DB, valeur string, utilisateur uuid.UUID) {
	capteur := &capteurReponse{ResponseWriter: c.Writer}
	c.Writer = capteur

	c.Next()

	maintenant := time.Now()
	maj := map[string]any{
		"code_http":   capteur.code,
		"terminee_le": maintenant,
	}

	// Seule une réponse réussie est rejouable. Une erreur peut être passagère
	// (solde momentanément insuffisant, service voisin indisponible) : la clé
	// est libérée pour que l'agent puisse réessayer.
	if capteur.code >= 200 && capteur.code < 300 {
		maj["statut"] = Terminee
		maj["reponse"] = json.RawMessage(capteur.body)
	} else {
		maj["statut"] = Echouee
	}

	if err := db.Model(&Key{}).
		Where("valeur = ? AND utilisateur_id = ?", valeur, utilisateur).
		Updates(maj).Error; err != nil {
		// L'opération métier a réussi : on ne la remet pas en cause pour un
		// échec d'écriture de la clé. On trace seulement.
		c.Error(err) //nolint:errcheck // journalisation uniquement
	}
}

// rejouer renvoie la réponse d'origine, ou refuse si elle n'est pas prête.
func rejouer(c *gin.Context, db *gorm.DB, valeur string, utilisateur uuid.UUID, empreinte string) {
	defer c.Abort()

	var existante Key
	err := db.Where("valeur = ? AND utilisateur_id = ?", valeur, utilisateur).First(&existante).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// Course extrêmement improbable : la clé a été purgée entre
			// l'insertion refusée et cette lecture. On demande un nouvel essai.
			response.Erreur(c, http.StatusConflict,
				"Opération en cours de traitement. Réessayez dans un instant.",
				"OPERATION_EN_COURS")
			return
		}
		response.Interne(c, err, "idempotence/relecture")
		return
	}

	// Même clé, corps différent : l'application réutilise une clé pour une
	// autre opération. C'est un bug côté client, pas une reprise.
	if existante.Empreinte != empreinte || existante.Path != c.Request.URL.Path {
		response.Erreur(c, http.StatusUnprocessableEntity,
			"Cette clé d'idempotence a déjà servi pour une opération différente.",
			"CLE_REUTILISEE")
		return
	}

	switch existante.Statut {
	case Terminee:
		// Reprise réussie : l'agent reçoit exactement la réponse initiale,
		// avec sa référence de transaction. Rien n'est réexécuté.
		c.Header("Idempotency-Replayed", "true")
		c.Data(existante.CodeHttp, "application/json; charset=utf-8", existante.Response)

	case Echouee:
		// La tentative précédente a échoué : on repart proprement.
		if err := db.Model(&Key{}).
			Where("valeur = ? AND utilisateur_id = ?", valeur, utilisateur).
			Update("statut", EnCours).Error; err != nil {
			response.Interne(c, err, "idempotence/reprise")
			return
		}
		response.Erreur(c, http.StatusConflict,
			"La tentative précédente a échoué. Relancez l'opération.",
			"REPRISE_POSSIBLE")

	default: // EnCours
		response.Erreur(c, http.StatusConflict,
			"Cette opération est déjà en cours de traitement. Patientez avant de réessayer.",
			"OPERATION_EN_COURS")
	}
}

// ─── Purge ───────────────────────────────────────────────────────────────────

// Purger supprime les clés expirées et débloque celles restées en cours.
//
// Une clé « en cours » qui traîne signale un processus interrompu en plein
// traitement. Passé un délai large, on la libère pour ne pas bloquer
// indéfiniment un agent.
func Purger(db *gorm.DB) (supprimees int64, debloquees int64, err error) {
	res := db.Where("created_at < ?", time.Now().Add(-DureeRetention)).Delete(&Key{})
	if res.Error != nil {
		return 0, 0, res.Error
	}
	supprimees = res.RowsAffected

	res = db.Model(&Key{}).
		Where("statut = ? AND created_at < ?", EnCours, time.Now().Add(-15*time.Minute)).
		Update("statut", Echouee)
	if res.Error != nil {
		return supprimees, 0, res.Error
	}

	return supprimees, res.RowsAffected, nil
}

// DemarrerPurge lance la purge en arrière-plan, une fois par heure.
func DemarrerPurge(db *gorm.DB) {
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			if _, _, err := Purger(db); err != nil {
				// Une purge ratée n'empêche pas le service de fonctionner.
				continue
			}
		}
	}()
}
