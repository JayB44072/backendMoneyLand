package main

import (
	"time"
)

type StatutAgenceSync string

const (
	AgenceEnLigne   StatutAgenceSync = "en_ligne"
	AgenceHorsLigne StatutAgenceSync = "hors_ligne"
	AgenceEchec     StatutAgenceSync = "echec"
)

// JournalSync donne à la Direction Générale l'état de santé du réseau : quelles
// agences sont en ligne, combien d'opérations attendent d'être remontées.
type JournalSync struct {
	AgenceCode          string           `gorm:"size:20;primaryKey" json:"agenceCode"`
	DerniereSyncOk      *time.Time       `json:"derniereSyncOk"`
	Statut              StatutAgenceSync `gorm:"size:20;not null;default:'hors_ligne'" json:"statut"`
	OperationsEnAttente int              `gorm:"not null;default:0" json:"operationsEnAttente"`
	DerniereErreur      *string          `gorm:"type:text" json:"derniereErreur"`
	UpdatedAt           time.Time        `json:"updatedAt"`
}

func (JournalSync) TableName() string { return "sync.journal_sync" }

// ─── Destinations d'une opération ───────────────────────────────────────────

// Une opération est confirmée dès qu'elle est enregistrée dans 2 des 3
// destinations : BDD locale, BDD du siège, email de l'entreprise. Les envois
// se font en parallèle, jamais en cascade.
type Destination string

const (
	DestBddLocale       Destination = "bdd_locale"
	DestBddSiege        Destination = "bdd_siege"
	DestEmailEntreprise Destination = "email_entreprise"
)

const QuorumConfirmation = 2

// ConfirmationOperation trace où une opération a été enregistrée.
type ConfirmationOperation struct {
	QueueID     string      `gorm:"type:uuid;primaryKey" json:"queueId"`
	Destination Destination `gorm:"size:30;primaryKey" json:"destination"`
	ConfirmeLe  time.Time   `json:"confirmeLe"`
}

func (ConfirmationOperation) TableName() string { return "sync.confirmations_operation" }
