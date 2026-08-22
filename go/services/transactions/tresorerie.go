package main

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/moneyland/mymofi/shared/organisation"
)

// Trésorerie du réseau.
//
// Chaque agence détient un coffre : les espèces physiquement disponibles sur
// le site. C'est de là que sortent les retraits et les décaissements de
// crédit, et c'est là qu'entrent les dépôts. Le siège (Douala) tient en plus
// la réserve du réseau, dans laquelle il puise pour réapprovisionner les
// agences à court de liquidités.
//
// Le coffre remplace les caisses individuelles comme référence de trésorerie :
// une seule vérité par agence, plutôt qu'un solde par caissière qu'il aurait
// fallu consolider à chaque lecture.

// DotationAgence est le fond alloué à l'ouverture d'un coffre d'agence.
const DotationAgence int64 = 3_000_000

// DotationSiege est la réserve du siège : elle sert à réapprovisionner tout
// le réseau, d'où un montant sans commune mesure avec celui d'une agence.
const DotationSiege int64 = 20_000_000

// SeuilAlerteDefaut — en dessous, une demande d'approvisionnement part
// automatiquement au siège. Une agence qui descend sous ce plancher ne peut
// plus honorer une grosse sortie sans se retrouver à sec.
const SeuilAlerteDefaut int64 = 500_000

type CoffreAgence struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	AgenceCode  string    `gorm:"size:20;uniqueIndex;not null" json:"agenceCode"`
	Solde       int64     `gorm:"not null;default:0" json:"solde"`
	SeuilAlerte int64     `gorm:"not null;default:500000" json:"seuilAlerte"`

	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (CoffreAgence) TableName() string { return "transactions.coffres_agence" }

// SousSeuil signale un coffre qui ne peut plus absorber une sortie
// importante.
func (c CoffreAgence) SousSeuil() bool { return c.Solde < c.SeuilAlerte }

type SensMouvement string

const (
	MouvementEntree SensMouvement = "entree"
	MouvementSortie SensMouvement = "sortie"
)

type TypeMouvementCoffre string

const (
	CoffreDepot             TypeMouvementCoffre = "depot"
	CoffreRetrait           TypeMouvementCoffre = "retrait"
	CoffreCredit            TypeMouvementCoffre = "decaissement_credit"
	CoffreApprovisionnement TypeMouvementCoffre = "approvisionnement"
	CoffrePrelevement       TypeMouvementCoffre = "prelevement"
	CoffreAjustement        TypeMouvementCoffre = "ajustement"
	// Revenu acquis à l'agence — part des pénalités de tontine, par exemple.
	// Distinct d'un dépôt : cette somme ne passe pas par la caisse, elle est
	// prélevée sur le compte d'un sociétaire.
	CoffreProduit TypeMouvementCoffre = "produit"
)

// MouvementCoffre est le grand livre du coffre : chaque variation y laisse
// une ligne, avec le solde avant et après. Recalculer un historique à partir
// du seul solde courant serait impossible.
type MouvementCoffre struct {
	ID         uuid.UUID           `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	AgenceCode string              `gorm:"size:20;not null;index" json:"agenceCode"`
	Type       TypeMouvementCoffre `gorm:"size:30;not null;index" json:"type"`
	Sens       SensMouvement       `gorm:"size:10;not null" json:"sens"`

	Montant    int64 `gorm:"not null" json:"montant"`
	SoldeAvant int64 `gorm:"not null" json:"soldeAvant"`
	SoldeApres int64 `gorm:"not null" json:"soldeApres"`

	Motif string `gorm:"size:300" json:"motif"`
	// Opération à l'origine du mouvement, quand il y en a une.
	TransactionID *uuid.UUID `gorm:"type:uuid;index" json:"transactionId"`
	EffectuePar   uuid.UUID  `gorm:"type:uuid;not null" json:"effectuePar"`

	CreatedAt time.Time `json:"createdAt"`
}

func (MouvementCoffre) TableName() string { return "transactions.mouvements_coffre" }

type StatutDemandeAppro string

const (
	ApproEnAttente StatutDemandeAppro = "en_attente"
	ApproApprouvee StatutDemandeAppro = "approuvee"
	ApproRefusee   StatutDemandeAppro = "refusee"
)

type OrigineDemande string

const (
	// Le solde est passé sous le seuil d'alerte.
	OrigineSeuil OrigineDemande = "seuil"
	// Une opération n'a pas pu être servie faute d'espèces.
	OrigineOperation OrigineDemande = "operation"
)

// DemandeApprovisionnement remonte au siège le besoin de liquidités d'une
// agence. Elle naît toute seule — franchissement du seuil ou opération
// bloquée — plutôt que d'attendre qu'un chef d'agence pense à la saisir.
type DemandeApprovisionnement struct {
	ID             uuid.UUID      `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	AgenceCode     string         `gorm:"size:20;not null;index" json:"agenceCode"`
	MontantDemande int64          `gorm:"not null" json:"montantDemande"`
	Origine        OrigineDemande `gorm:"size:20;not null" json:"origine"`
	Motif          string         `gorm:"size:300" json:"motif"`

	Statut StatutDemandeAppro `gorm:"size:20;not null;default:'en_attente';index" json:"statut"`

	MontantAccorde *int64 `json:"montantAccorde"`
	// Agence dans laquelle le siège a puisé, s'il n'a pas servi sur sa
	// propre réserve.
	AgenceSource *string    `gorm:"size:20" json:"agenceSource"`
	TraiteePar   *uuid.UUID `gorm:"type:uuid" json:"traiteePar"`
	TraiteeLe    *time.Time `json:"traiteeLe"`
	MotifRefus   *string    `gorm:"size:300" json:"motifRefus"`

	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (DemandeApprovisionnement) TableName() string {
	return "transactions.demandes_approvisionnement"
}

// ─── Formes échangées ────────────────────────────────────────────────────────

// EtatCoffre est ce qu'affiche l'écran de trésorerie.
type EtatCoffre struct {
	Coffre         CoffreAgence              `json:"coffre"`
	AgenceNom      string                    `json:"agenceNom"`
	EstSiege       bool                      `json:"estSiege"`
	SousSeuil      bool                      `json:"sousSeuil"`
	EntreesJour    int64                     `json:"entreesJour"`
	SortiesJour    int64                     `json:"sortiesJour"`
	DemandeEnCours *DemandeApprovisionnement `json:"demandeEnCours"`
	// Opérations gelées faute de liquidités.
	OperationsEnAttente int64 `json:"operationsEnAttente"`
	MontantGele         int64 `json:"montantGele"`
}

// ─── Amorçage ────────────────────────────────────────────────────────────────

// initialiserCoffres crée un coffre par agence au premier démarrage.
//
// Les coffres existants ne sont jamais réécrits : un redémarrage ne doit pas
// remettre la trésorerie à sa dotation d'origine et effacer une journée
// d'encaissements.
func initialiserCoffres(db *gorm.DB) error {
	for _, ag := range organisation.Agences {
		var nb int64
		if err := db.Model(&CoffreAgence{}).
			Where("agence_code = ?", ag.Code).Count(&nb).Error; err != nil {
			return err
		}
		if nb > 0 {
			continue
		}

		dotation := DotationAgence
		if ag.Type == organisation.SiteSiege {
			dotation = DotationSiege
		}
		if err := db.Create(&CoffreAgence{
			AgenceCode:  ag.Code,
			Solde:       dotation,
			SeuilAlerte: SeuilAlerteDefaut,
		}).Error; err != nil {
			return err
		}
	}
	return nil
}

// ─── Mouvements ──────────────────────────────────────────────────────────────

// chargerCoffreVerrouille lit le coffre avec SELECT ... FOR UPDATE.
//
// Deux retraits simultanés dans la même agence liraient sinon le même solde
// et pourraient décaisser deux fois les mêmes billets.
func chargerCoffreVerrouille(tx *gorm.DB, agenceCode string) (CoffreAgence, error) {
	var coffre CoffreAgence
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		First(&coffre, "agence_code = ?", agenceCode).Error
	return coffre, err
}

// bougerCoffre applique une variation et journalise la ligne correspondante.
//
// Ne vérifie pas la disponibilité : c'est à l'appelant de décider ce qu'il
// fait d'un coffre trop maigre — refuser, geler l'opération, ou passer outre
// pour un ajustement d'inventaire.
func bougerCoffre(
	tx *gorm.DB,
	agenceCode string,
	typeMvt TypeMouvementCoffre,
	sens SensMouvement,
	montant int64,
	motif string,
	transactionID *uuid.UUID,
	effectuePar uuid.UUID,
) (CoffreAgence, error) {
	coffre, err := chargerCoffreVerrouille(tx, agenceCode)
	if err != nil {
		return CoffreAgence{}, err
	}

	avant := coffre.Solde
	apres := avant + montant
	if sens == MouvementSortie {
		apres = avant - montant
	}

	if err := tx.Model(&CoffreAgence{}).
		Where("agence_code = ?", agenceCode).
		Update("solde", apres).Error; err != nil {
		return CoffreAgence{}, err
	}

	if err := tx.Create(&MouvementCoffre{
		AgenceCode:    agenceCode,
		Type:          typeMvt,
		Sens:          sens,
		Montant:       montant,
		SoldeAvant:    avant,
		SoldeApres:    apres,
		Motif:         motif,
		TransactionID: transactionID,
		EffectuePar:   effectuePar,
	}).Error; err != nil {
		return CoffreAgence{}, err
	}

	coffre.Solde = apres
	return coffre, nil
}
