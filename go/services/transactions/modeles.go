package main

import (
	"time"

	"github.com/google/uuid"

	"github.com/moneyland/mymofi/shared/organisation"
)

type TypeTransaction string

const (
	TxDepot              TypeTransaction = "depot"
	TxRetrait            TypeTransaction = "retrait"
	TxTransfertEnvoi     TypeTransaction = "transfert_envoi"
	TxTransfertReception TypeTransaction = "transfert_reception"
	TxDepotMobileMoney   TypeTransaction = "depot_mobile_money"
	TxRetraitMobileMoney TypeTransaction = "retrait_mobile_money"
	TxFrais              TypeTransaction = "frais"
)

type CanalTransaction string

const (
	CanalGuichet     CanalTransaction = "guichet"
	CanalMobile      CanalTransaction = "mobile"
	CanalMobileMoney CanalTransaction = "mobile_money"
	CanalCollecte    CanalTransaction = "collecte"
	CanalVirement    CanalTransaction = "virement"
)

type StatutTransaction string

const (
	TxEnAttenteValidation StatutTransaction = "en_attente_validation"
	// Opération acceptée sur le fond, mais que le coffre de l'agence ne peut
	// pas servir : elle attend un approvisionnement du siège. Le compte du
	// client n'est pas encore débité — l'argent n'a pas bougé.
	TxEnAttenteFonds StatutTransaction = "en_attente_fonds"
	TxConfirme       StatutTransaction = "confirme"
	TxRejete         StatutTransaction = "rejete"
	TxAnnule         StatutTransaction = "annule"
)

// Transaction est le registre immuable des mouvements d'argent.
//
// Les soldes avant/après sont figés à l'écriture : c'est ce qui permet de
// reconstituer l'historique d'un compte et de détecter toute incohérence.
// Tous les montants sont en FCFA entiers — jamais de flottant.
type Transaction struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	Reference string    `gorm:"size:40;uniqueIndex;not null" json:"reference"`

	CompteID            uuid.UUID  `gorm:"type:uuid;not null;index" json:"compteId"`
	CompteDestinationID *uuid.UUID `gorm:"type:uuid;index" json:"compteDestinationId"`

	Type   TypeTransaction   `gorm:"size:30;not null;index" json:"type"`
	Canal  CanalTransaction  `gorm:"size:20;not null" json:"canal"`
	Statut StatutTransaction `gorm:"size:30;not null;default:'confirme';index" json:"statut"`

	Montant           int64 `gorm:"not null" json:"montant"`
	Frais             int64 `gorm:"not null;default:0" json:"frais"`
	MontantCommission int64 `gorm:"not null;default:0" json:"montantCommission"`
	SoldeAvant        int64 `gorm:"not null" json:"soldeAvant"`
	SoldeApres        int64 `gorm:"not null" json:"soldeApres"`

	// Taux appliqué au moment de l'opération — figé pour l'auditabilité.
	TauxCommission *float64 `gorm:"type:decimal(5,4)" json:"tauxCommission"`

	OperateurMobile *string `gorm:"size:50" json:"operateurMobile"`
	// Numéro Mobile Money utilisé. Sans lui, un client qui possède plusieurs
	// numéros ne peut pas savoir depuis lequel l'opération a été faite, et un
	// litige avec l'opérateur devient impossible à instruire.
	TelephoneMobile  *string `gorm:"size:20" json:"telephoneMobile"`
	ReferenceExterne *string `gorm:"size:100" json:"referenceExterne"`
	Description      *string `gorm:"size:255" json:"description"`

	// Tout retrait au-delà du seuil attend l'aval de la Direction Générale.
	NecessiteValidation bool       `gorm:"not null;default:false;index" json:"necessiteValidation"`
	ValidePar           *uuid.UUID `gorm:"type:uuid" json:"validePar"`
	ValideLe            *time.Time `json:"valideLe"`
	MotifRejet          *string    `gorm:"type:text" json:"motifRejet"`

	AgenceCode  string    `gorm:"size:20;not null;index" json:"agenceCode"`
	EffectuePar uuid.UUID `gorm:"type:uuid;not null;index" json:"effectuePar"`

	// Session de caisse à laquelle l'opération est rattachée. Nul pour les
	// opérations qui ne passent pas par une caisse physique — mobile money,
	// virement de compte à compte.
	SessionCaisseID *uuid.UUID `gorm:"type:uuid;index" json:"sessionCaisseId"`

	CreatedAt time.Time  `json:"createdAt"`
	SyncedAt  *time.Time `json:"syncedAt"`
}

func (Transaction) TableName() string { return "transactions.transactions" }

// CompteLecture reflète comptes.comptes_bancaires en lecture seule.
//
// Le service Transactions écrit le solde par UPDATE ciblé sous verrou, mais ne
// possède pas la table : la propriété reste au service Comptes.
type CompteLecture struct {
	ID uuid.UUID `gorm:"type:uuid;primaryKey"`
	// Titulaire du compte dans auth.utilisateurs — source de vérité des clients.
	UtilisateurID uuid.UUID                `gorm:"type:uuid"`
	NumeroCompte  string                   `gorm:"size:30"`
	Type          organisation.CodeProduit `gorm:"size:5"`
	Solde         int64
	Statut        string `gorm:"size:20"`
	AgenceCode    string `gorm:"size:20"`
}

func (CompteLecture) TableName() string { return "comptes.comptes_bancaires" }

// SoldeDisponible retranche le minimum contractuel à laisser sur le compte.
func (c CompteLecture) SoldeDisponible() int64 {
	cond, ok := organisation.Conditions[c.Type]
	if !ok {
		return c.Solde
	}
	dispo := c.Solde - cond.MinimumEnCompte
	if dispo < 0 {
		return 0
	}
	return dispo
}

// ConfigLecture donne accès aux seuils pilotés par la Direction Générale.
type ConfigLecture struct {
	Cle    string `gorm:"size:100;primaryKey"`
	Valeur string `gorm:"type:text"`
}

func (ConfigLecture) TableName() string { return "preferences.configuration_systeme" }
