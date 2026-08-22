package main

import (
	"time"

	"github.com/google/uuid"

	"github.com/moneyland/mymofi/shared/organisation"
)

// ClientAuth représente un client tel qu'il existe dans auth.utilisateurs.
// C'est la source de vérité : pas de table comptes.clients.
type ClientAuth struct {
	ID        uuid.UUID `json:"id"`
	Prenom    string    `json:"prenom"`
	Nom       string    `json:"nom"`
	Telephone string    `json:"telephone"`
	Email     *string   `json:"email"`
	Agence    string    `json:"agenceRattachement"`
	Actif     bool      `json:"actif"`
	Racine    string    `json:"racine"`
	// Identifiant attribué par MoneyLand à l'inscription.
	NumeroSocietaire *string `json:"numeroSocietaire"`
	// Numéro d'Identifiant Unique délivré par l'administration fiscale, saisi
	// par le sociétaire.
	Niu         *string   `json:"niu"`
	PhotoProfil *string   `json:"photoProfil"`
	VerifieIa   bool      `json:"verifieIa"`
	CreatedAt   time.Time `json:"createdAt"`

	// Parts sociales acquises, en FCFA, et qualité qui en découle.
	PartsSociales int64  `json:"partsSociales"`
	Qualite       string `json:"qualite"`

	// Dossiers d'ouverture encore dans le circuit (guichet ou chef d'agence).
	// Compté par le serveur : le desktop n'a pas à parcourir tous les comptes
	// de tous les clients pour savoir lesquels attendent une décision.
	DossiersEnAttente int `json:"dossiersEnAttente"`

	// Restriction en lecture seule, posée par une agence et bornée dans le temps.
	LectureSeuleJusqua *time.Time `json:"lectureSeuleJusqua"`
	MotifRestriction   *string    `json:"motifRestriction"`

	// Etat résume les deux drapeaux ci-dessus pour l'affichage et le tri :
	// « actif », « restreint » ou « desactive ». Calculé côté serveur pour que
	// desktop et mobile ne puissent pas diverger sur la règle.
	Etat string `json:"etat"`
}

// QualiteClient distingue l'usager du membre.
//
// Ouvrir un compte fait de vous un usager : vous avez droit aux services de la
// microfinance classique. Vous ne devenez membre qu'après avoir complété votre
// part sociale à 14 000 FCFA — c'est elle qui ouvre les dividendes, les
// avantages socio-économiques et la participation à la gestion.
//
// L'ancienneté n'y change rien : un sociétaire inscrit depuis dix ans sans part
// sociale reste un usager.
func QualiteClient(partsSociales int64) string {
	return string(organisation.Qualite(partsSociales))
}

// EtatClient dérive l'état affichable d'un client.
//
// La désactivation prime sur la restriction : un compte fermé n'est pas
// « restreint », il est fermé.
func EtatClient(actif bool, lectureSeuleJusqua *time.Time) string {
	if !actif {
		return "desactive"
	}
	if lectureSeuleJusqua != nil && lectureSeuleJusqua.After(time.Now()) {
		return "restreint"
	}
	return "actif"
}

// StatutCompte suit le cycle de vie d'un compte bancaire.
//
// Le circuit d'ouverture passe par trois mains distinctes :
//
//	en_attente ──(guichetière vérifie les pièces)──▶ transmis_chef
//	transmis_chef ──(chef d'agence approuve)──▶ en_attente_paiement
//	en_attente_paiement ──(le client règle)──▶ actif
//	transmis_chef ──(chef d'agence rejette)──▶ refuse
//	en_attente_paiement ──(délai dépassé)──▶ expire
//
// Le client ne paie qu'APRÈS validation de son dossier, jamais avant.
// Encaisser d'abord poserait un problème insoluble en cas de rejet : le
// sociétaire n'a pas encore de compte, il n'existe donc aucun support pour
// lui restituer son argent autrement qu'en espèces au guichet, sans trace
// bancaire. En déplaçant le paiement après la décision, on n'encaisse que ce
// qui va effectivement devenir un compte.
type StatutCompte string

const (
	CompteEnAttente       StatutCompte = "en_attente"          // soumis, au guichet
	CompteTransmisChef    StatutCompte = "transmis_chef"       // vérifié, chez le chef d'agence
	CompteAttentePaiement StatutCompte = "en_attente_paiement" // approuvé, le client doit régler
	CompteActif           StatutCompte = "actif"
	CompteRefuse          StatutCompte = "refuse"
	CompteExpire          StatutCompte = "expire" // délai de paiement dépassé
	CompteSuspendu        StatutCompte = "suspendu"
	CompteFerme           StatutCompte = "ferme"
)

// DelaiPaiement borne le temps laissé au sociétaire pour régler après
// validation de son dossier.
//
// Deux jours : assez pour réunir la somme et passer en agence, assez court
// pour qu'un numéro de compte réservé ne le reste pas indéfiniment.
const DelaiPaiement = 48 * time.Hour

// CompteListe enveloppe CompteBancaire avec le nom du titulaire pour la liste
// du personnel (le nom vient du schéma auth, pas du schéma comptes).
type CompteListe struct {
	CompteBancaire
	ClientPrenom string `json:"clientPrenom"`
	ClientNom    string `json:"clientNom"`
}

// CompteBancaire — le solde est en FCFA entiers, jamais en flottant.
type CompteBancaire struct {
	ID              uuid.UUID                `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UtilisateurID   uuid.UUID                `gorm:"type:uuid;not null;index" json:"utilisateurId"`
	NumeroCompte    string                   `gorm:"size:30;uniqueIndex;not null" json:"numeroCompte"`
	Type            organisation.CodeProduit `gorm:"size:5;not null;index" json:"type"`
	Solde           int64                    `gorm:"not null;default:0" json:"solde"`
	Statut          StatutCompte             `gorm:"size:20;not null;default:'en_attente';index" json:"statut"`
	AgenceCode      string                   `gorm:"size:20;not null;index" json:"agenceCode"`
	MotifSuspension *string                  `gorm:"type:text" json:"motifSuspension"`

	// Traçabilité du circuit d'ouverture : qui a vérifié, qui a tranché.
	VerifiePar *uuid.UUID `gorm:"type:uuid" json:"verifiePar"` // guichetière
	VerifieLe  *time.Time `json:"verifieLe"`
	ValidePar  *uuid.UUID `gorm:"type:uuid" json:"validePar"` // chef d'agence
	ValideLe   *time.Time `json:"valideLe"`
	MotifRefus *string    `gorm:"type:text" json:"motifRefus"`

	// Règlement des modalités d'adhésion, exigible une fois le dossier validé.
	// MontantAPayer est figé à la validation : un changement de tarif ne doit
	// pas s'appliquer à un sociétaire déjà prévenu du montant.
	MontantAPayer     int64      `gorm:"not null;default:0" json:"montantAPayer"`
	PaiementAvant     *time.Time `json:"paiementAvant"`
	PayeLe            *time.Time `json:"payeLe"`
	ReferencePaiement *string    `gorm:"size:60" json:"referencePaiement"`

	// Coordonnées GPS et adresse transmises par le client depuis l'application
	// mobile. Ce n'est pas un fichier scannable : c'est une chaîne de texte.
	Localisation *string `gorm:"type:text" json:"localisation"`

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
	ID            uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	UtilisateurID uuid.UUID  `gorm:"type:uuid;not null;index" json:"utilisateurId"`
	CompteID      *uuid.UUID `gorm:"type:uuid;index" json:"compteId"`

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
	Client    ClientAuth     `json:"client"`
	Compte    CompteBancaire `json:"compte"`
	Documents []DocumentKyc  `json:"documents"`
}

// FicheClient est la vue complète d'un sociétaire.
type FicheClient struct {
	Client    ClientAuth       `json:"client"`
	Comptes   []CompteBancaire `json:"comptes"`
	Documents []DocumentKyc    `json:"documents"`
}
