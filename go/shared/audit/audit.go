// Package audit écrit le journal des actions sensibles et alimente la file de
// synchronisation vers le siège (pattern Transactional Outbox — aucun Kafka ni
// RabbitMQ).
package audit

import (
	"encoding/json"
	"log"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ─── Journal d'audit ────────────────────────────────────────────────────────

// JournalAudit trace qui a fait quoi, quand et depuis quelle agence.
type JournalAudit struct {
	ID               uuid.UUID       `gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
	UtilisateurID    uuid.UUID       `gorm:"type:uuid;not null;index"`
	Action           string          `gorm:"size:100;not null;index"`
	SchemaCible      string          `gorm:"size:50"`
	TableCible       string          `gorm:"size:100"`
	EnregistrementID *uuid.UUID      `gorm:"type:uuid"`
	Details          json.RawMessage `gorm:"type:jsonb"`
	IP               string          `gorm:"size:45"`
	AgenceCode       string          `gorm:"size:20;not null;index"`
	CreatedAt        time.Time
}

func (JournalAudit) TableName() string { return "sync.journal_audit" }

// Actions journalisées.
const (
	ActionConnexion           = "connexion"
	ActionDeconnexion         = "deconnexion"
	ActionCreationCompte      = "creation_compte"
	ActionValidationCompte    = "validation_compte"
	ActionDepot               = "depot"
	ActionRetrait             = "retrait"
	ActionVirement            = "virement"
	ActionValidationRetraitDG = "validation_retrait_dg"
	ActionDemandeCredit       = "demande_credit"
	ActionVoteComite          = "vote_comite"
	ActionValidationCredit    = "validation_credit"
	ActionValidationCollecte  = "validation_collecte"
	ActionCreationPersonnel      = "creation_personnel"
	ActionModificationPersonnel  = "modification_personnel"
	ActionSuppressionPersonnel   = "suppression_personnel"
	ActionBlocagePersonnel       = "blocage_personnel"
	ActionModificationConfig     = "modification_config"
)

// Entree décrit une action à journaliser.
type Entree struct {
	UtilisateurID    uuid.UUID
	Action           string
	SchemaCible      string
	TableCible       string
	EnregistrementID *uuid.UUID
	Details          any
	IP               string
	AgenceCode       string
}

// Journaliser écrit dans le journal d'audit.
//
// À appeler DANS la transaction de l'opération métier : si l'opération est
// annulée, sa trace doit l'être aussi. Une écriture d'audit qui échoue ne doit
// jamais faire échouer l'opération elle-même — l'erreur est journalisée.
func Journaliser(tx *gorm.DB, e Entree) {
	var details json.RawMessage
	if e.Details != nil {
		brut, err := json.Marshal(e.Details)
		if err != nil {
			log.Printf("audit: cannot marshal details for %s: %v", e.Action, err)
		} else {
			details = brut
		}
	}

	entree := JournalAudit{
		UtilisateurID:    e.UtilisateurID,
		Action:           e.Action,
		SchemaCible:      e.SchemaCible,
		TableCible:       e.TableCible,
		EnregistrementID: e.EnregistrementID,
		Details:          details,
		IP:               e.IP,
		AgenceCode:       e.AgenceCode,
	}

	if err := tx.Create(&entree).Error; err != nil {
		log.Printf("audit: cannot write entry for %s: %v", e.Action, err)
	}
}

// ─── File de synchronisation (Transactional Outbox) ─────────────────────────

type StatutSync string

const (
	SyncEnAttente StatutSync = "en_attente"
	SyncEnvoye    StatutSync = "envoye"
	SyncConfirme  StatutSync = "confirme"
	SyncEchec     StatutSync = "echec"
)

type OperationSync string

const (
	OpInsert OperationSync = "insert"
	OpUpdate OperationSync = "update"
	OpDelete OperationSync = "delete"
)

// QueueSync remplace Kafka/RabbitMQ : chaque opération locale y est déposée
// dans la même transaction que l'écriture métier. Le service Sync la vide dès
// que la connexion vers le siège est disponible.
type QueueSync struct {
	ID                 uuid.UUID       `gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
	AgenceSource       string          `gorm:"size:20;not null;index"`
	SchemaCible        string          `gorm:"size:50;not null"`
	TableCible         string          `gorm:"size:100;not null"`
	Operation          OperationSync   `gorm:"size:10;not null"`
	EnregistrementID   uuid.UUID       `gorm:"type:uuid;not null"`
	Payload            json.RawMessage `gorm:"type:jsonb;not null"`
	Statut             StatutSync      `gorm:"size:20;not null;default:'en_attente';index"`
	Tentatives         int             `gorm:"not null;default:0"`
	ProchaineTentative *time.Time
	Erreur             string `gorm:"type:text"`
	CreatedAt          time.Time
}

func (QueueSync) TableName() string { return "sync.queue_sync" }

// AFileDattente dépose une opération dans la file de synchronisation.
//
// Appel obligatoire DANS la transaction métier : c'est ce qui garantit qu'une
// opération enregistrée localement finira toujours par remonter au siège, même
// si internet est coupé au moment de l'écriture.
func AFileDattente(tx *gorm.DB, agenceSource, schemaCible, tableCible string,
	operation OperationSync, enregistrementID uuid.UUID, payload any) error {

	brut, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	return tx.Create(&QueueSync{
		AgenceSource:     agenceSource,
		SchemaCible:      schemaCible,
		TableCible:       tableCible,
		Operation:        operation,
		EnregistrementID: enregistrementID,
		Payload:          brut,
		Statut:           SyncEnAttente,
	}).Error
}
