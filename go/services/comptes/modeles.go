package main

import (
	"time"

	"github.com/google/uuid"

	"github.com/moneyland/mymofi/shared/organisation"
)

// Client est la fiche d'un sociétaire de MoneyLand Finances.
type Client struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UtilisateurID uuid.UUID `gorm:"type:uuid;uniqueIndex;not null" json:"utilisateurId"`

	Prenom        string  `gorm:"size:100;not null" json:"prenom"`
	Nom           string  `gorm:"size:100;not null" json:"nom"`
	DateNaissance string  `gorm:"type:date;not null" json:"dateNaissance"`
	LieuNaissance *string `gorm:"size:150" json:"lieuNaissance"`
	Nationalite   *string `gorm:"size:100" json:"nationalite"`
	Profession    *string `gorm:"size:150" json:"profession"`
	Adresse       *string `gorm:"size:255" json:"adresse"`
	Telephone     string  `gorm:"size:20;not null;index" json:"telephone"`
	Email         *string `gorm:"size:150" json:"email"`
	PhotoProfil   *string `gorm:"size:500" json:"photoProfil"`

	NumeroMembre       string `gorm:"size:20;uniqueIndex;not null" json:"numeroMembre"`
	AgenceRattachement string `gorm:"size:20;not null;index" json:"agenceRattachement"`

	// Renseigné par le service IA après comparaison CNI / selfie.
	VerifieIa bool `gorm:"not null;default:false" json:"verifieIa"`

	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (Client) TableName() string { return "comptes.clients" }

// StatutCompte suit le cycle de vie d'un compte bancaire.
//
// Le circuit d'ouverture passe par deux mains distinctes :
//
//	en_attente ──(guichetière vérifie les pièces)──▶ transmis_chef
//	transmis_chef ──(chef d'agence approuve)──▶ actif
//	transmis_chef ──(chef d'agence rejette)──▶ refuse
//
// La guichetière ne peut pas activer un compte ; le chef d'agence ne voit
// que les dossiers déjà vérifiés. Chaque étape notifie le client.
type StatutCompte string

const (
	CompteEnAttente    StatutCompte = "en_attente"    // soumis, au guichet
	CompteTransmisChef StatutCompte = "transmis_chef" // vérifié, chez le chef d'agence
	CompteActif        StatutCompte = "actif"
	CompteRefuse       StatutCompte = "refuse"
	CompteSuspendu     StatutCompte = "suspendu"
	CompteFerme        StatutCompte = "ferme"
)

// CompteBancaire — le solde est en FCFA entiers, jamais en flottant.
type CompteBancaire struct {
	ID            uuid.UUID                `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	ClientID      uuid.UUID                `gorm:"type:uuid;not null;index" json:"clientId"`
	NumeroCompte  string                   `gorm:"size:30;uniqueIndex;not null" json:"numeroCompte"`
	Type          organisation.CodeProduit `gorm:"size:5;not null;index" json:"type"`
	Solde         int64                    `gorm:"not null;default:0" json:"solde"`
	Statut        StatutCompte             `gorm:"size:20;not null;default:'en_attente';index" json:"statut"`
	AgenceCode    string                   `gorm:"size:20;not null;index" json:"agenceCode"`
	MotifSuspension *string                `gorm:"type:text" json:"motifSuspension"`

	// Traçabilité du circuit d'ouverture : qui a vérifié, qui a tranché.
	VerifiePar *uuid.UUID `gorm:"type:uuid" json:"verifiePar"` // guichetière
	VerifieLe  *time.Time `json:"verifieLe"`
	ValidePar  *uuid.UUID `gorm:"type:uuid" json:"validePar"` // chef d'agence
	ValideLe   *time.Time `json:"valideLe"`
	MotifRefus *string    `gorm:"type:text" json:"motifRefus"`

	CreatedAt time.Time  `json:"createdAt"`
	UpdatedAt time.Time  `json:"updatedAt"`
	SyncedAt  *time.Time `json:"syncedAt"`
}

func (CompteBancaire) TableName() string { return "comptes.comptes_bancaires" }

// SoldeDisponible retranche le minimum à laisser en compte.
func (c CompteBancaire) SoldeDisponible() int64 {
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

// DocumentKyc est une pièce justificative scannée puis validée en agence.
type DocumentKyc struct {
	ID       uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	ClientID uuid.UUID  `gorm:"type:uuid;not null;index" json:"clientId"`
	CompteID *uuid.UUID `gorm:"type:uuid;index" json:"compteId"`

	// cni_recto, cni_verso, selfie, photo_4x4, plan_localisation,
	// recepisse, statuts, pv_election, pv_signataires,
	// carte_contribuable, attestation_non_redevance, registre_commerce,
	// statuts_societe, pouvoir_dirigeants
	TypeDocument  string `gorm:"size:60;not null" json:"typeDocument"`
	CheminFichier string `gorm:"size:500;not null" json:"cheminFichier"`

	Valide    bool       `gorm:"not null;default:false" json:"valide"`
	ValidePar *uuid.UUID `gorm:"type:uuid" json:"validePar"`
	ValideLe  *time.Time `json:"valideLe"`

	CreatedAt time.Time `json:"createdAt"`
}

func (DocumentKyc) TableName() string { return "comptes.documents_kyc" }

// MembreAssociation — bureau d'une association ou d'un GIC (compte CA).
type MembreAssociation struct {
	ID              uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CompteID        uuid.UUID `gorm:"type:uuid;not null;index" json:"compteId"`
	NomComplet      string    `gorm:"size:200;not null" json:"nomComplet"`
	RoleAssociation string    `gorm:"size:100" json:"roleAssociation"`
	EstSignataire   bool      `gorm:"not null;default:false" json:"estSignataire"`
	CreatedAt       time.Time `json:"createdAt"`
}

func (MembreAssociation) TableName() string { return "comptes.membres_association" }

// DirigeantEntreprise — dirigeants habilités d'une société (compte CE).
type DirigeantEntreprise struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CompteID      uuid.UUID `gorm:"type:uuid;not null;index" json:"compteId"`
	NomComplet    string    `gorm:"size:200;not null" json:"nomComplet"`
	Fonction      string    `gorm:"size:100" json:"fonction"`
	EstSignataire bool      `gorm:"not null;default:false" json:"estSignataire"`
	CreatedAt     time.Time `json:"createdAt"`
}

func (DirigeantEntreprise) TableName() string { return "comptes.dirigeants_entreprise" }

// ─── Formes échangées avec les applications ─────────────────────────────────

// DossierAValider regroupe tout ce que le chef d'agence doit examiner.
type DossierAValider struct {
	Client    Client         `json:"client"`
	Compte    CompteBancaire `json:"compte"`
	Documents []DocumentKyc  `json:"documents"`
}

// FicheClient est la vue complète d'un sociétaire.
type FicheClient struct {
	Client    Client           `json:"client"`
	Comptes   []CompteBancaire `json:"comptes"`
	Documents []DocumentKyc    `json:"documents"`
}
