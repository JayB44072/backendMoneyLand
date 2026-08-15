package main

import (
	"time"

	"github.com/google/uuid"

	"github.com/moneyland/mymofi/shared/organisation"
)

type StatutDemande string

const (
	DemandeSoumise         StatutDemande = "soumise"
	DemandeEnAnalyse       StatutDemande = "en_analyse"
	DemandeEnComiteAgence  StatutDemande = "en_comite_agence"
	DemandeEnComiteGeneral StatutDemande = "en_comite_general"
	DemandeAccordee        StatutDemande = "accordee"
	DemandeRefusee         StatutDemande = "refusee"
	DemandeAnnulee         StatutDemande = "annulee"
)

// DemandeCredit suit le dossier depuis le guichet jusqu'à la décision du comité.
type DemandeCredit struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	Reference string    `gorm:"size:40;uniqueIndex;not null" json:"reference"`
	ClientID  uuid.UUID `gorm:"type:uuid;not null;index" json:"clientId"`

	TypeCredit     organisation.TypeCredit `gorm:"size:30;not null" json:"typeCredit"`
	MontantDemande int64                   `gorm:"not null" json:"montantDemande"`
	DureeMois      int                     `gorm:"not null" json:"dureeMois"`
	Objet          *string                 `gorm:"type:text" json:"objet"`

	// Renseignés par le service IA (Python) — aide à la décision, jamais la
	// décision elle-même : le vote du comité reste souverain.
	ScoreIa          *float64 `gorm:"type:decimal(5,2)" json:"scoreIa"`
	RecommandationIa *string  `gorm:"type:text" json:"recommandationIa"`

	ComiteCompetent organisation.Comite `gorm:"size:20;not null" json:"comiteCompetent"`
	Statut          StatutDemande       `gorm:"size:30;not null;default:'soumise';index" json:"statut"`
	MotifRefus      *string             `gorm:"type:text" json:"motifRefus"`

	AgenceCode string    `gorm:"size:20;not null;index" json:"agenceCode"`
	SoumisPar  uuid.UUID `gorm:"type:uuid;not null" json:"soumisPar"`

	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (DemandeCredit) TableName() string { return "credits.demandes_credit" }

type Decision string

const (
	VotePour       Decision = "pour"
	VoteContre     Decision = "contre"
	VoteAbstention Decision = "abstention"
)

// VoteComite — un membre ne vote qu'une fois par demande (index unique).
type VoteComite struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	DemandeID   uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_vote_unique" json:"demandeId"`
	MembreID    uuid.UUID `gorm:"type:uuid;not null;uniqueIndex:idx_vote_unique" json:"membreId"`
	MembreNom   string    `gorm:"size:200" json:"membreNom"`
	Vote        Decision  `gorm:"size:15;not null" json:"vote"`
	Commentaire *string   `gorm:"type:text" json:"commentaire"`
	CreatedAt   time.Time `json:"createdAt"`
}

func (VoteComite) TableName() string { return "credits.votes_comite" }

type StatutCredit string

const (
	CreditActif    StatutCredit = "actif"
	CreditSolde    StatutCredit = "solde"
	CreditEnRetard StatutCredit = "en_retard"
	CreditDeclasse StatutCredit = "declasse"
)

// Credit naît d'une demande accordée. Tous les montants sont en FCFA entiers.
type Credit struct {
	ID        uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	DemandeID uuid.UUID `gorm:"type:uuid;not null;uniqueIndex" json:"demandeId"`
	ClientID  uuid.UUID `gorm:"type:uuid;not null;index" json:"clientId"`
	CompteID  uuid.UUID `gorm:"type:uuid;not null" json:"compteId"`

	Montant          int64   `gorm:"not null" json:"montant"`
	TauxInteret      float64 `gorm:"type:decimal(5,2);not null" json:"tauxInteret"`
	DureeMois        int     `gorm:"not null" json:"dureeMois"`
	Mensualite       int64   `gorm:"not null" json:"mensualite"`
	TotalARembourser int64   `gorm:"not null" json:"totalARembourser"`
	MontantRembourse int64   `gorm:"not null;default:0" json:"montantRembourse"`

	Statut     StatutCredit `gorm:"size:20;not null;default:'actif';index" json:"statut"`
	DateDebut  string       `gorm:"type:date;not null" json:"dateDebut"`
	DateFin    string       `gorm:"type:date;not null" json:"dateFin"`
	AgenceCode string       `gorm:"size:20;not null;index" json:"agenceCode"`

	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (Credit) TableName() string { return "credits.credits" }

// ResteDu est ce que le client doit encore.
func (c Credit) ResteDu() int64 {
	reste := c.TotalARembourser - c.MontantRembourse
	if reste < 0 {
		return 0
	}
	return reste
}

type StatutEcheance string

const (
	EcheanceAVenir             StatutEcheance = "a_venir"
	EcheancePayee              StatutEcheance = "paye"
	EcheanceEnRetard           StatutEcheance = "en_retard"
	EcheancePartiellementPayee StatutEcheance = "partiellement_paye"
)

// Echeance — une ligne par mois de remboursement.
type Echeance struct {
	ID       uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CreditID uuid.UUID `gorm:"type:uuid;not null;index" json:"creditId"`
	Numero   int       `gorm:"not null" json:"numero"`

	DateEcheance   string `gorm:"type:date;not null;index" json:"dateEcheance"`
	CapitalDu      int64  `gorm:"not null" json:"capitalDu"`
	InteretDu      int64  `gorm:"not null" json:"interetDu"`
	MontantTotalDu int64  `gorm:"not null" json:"montantTotalDu"`
	MontantPaye    int64  `gorm:"not null;default:0" json:"montantPaye"`

	DatePaiement *string        `gorm:"type:date" json:"datePaiement"`
	Statut       StatutEcheance `gorm:"size:25;not null;default:'a_venir';index" json:"statut"`

	UpdatedAt time.Time `json:"updatedAt"`
}

func (Echeance) TableName() string { return "credits.echeances" }

// GarantieCredit — bien mis en garantie. La valeur estimée par l'IA est
// indicative : c'est l'estimation manuelle qui fait foi.
type GarantieCredit struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CreditID     uuid.UUID `gorm:"type:uuid;not null;index" json:"creditId"`
	TypeGarantie string    `gorm:"size:100" json:"typeGarantie"`
	Description  *string   `gorm:"type:text" json:"description"`

	ValeurEstimee   *int64  `json:"valeurEstimee"`
	ValeurEstimeeIa *int64  `json:"valeurEstimeeIa"`
	PhotoChemin     *string `gorm:"size:500" json:"photoChemin"`

	CreatedAt time.Time `json:"createdAt"`
}

func (GarantieCredit) TableName() string { return "credits.garanties_credit" }

// ─── Lectures inter-services ────────────────────────────────────────────────

type ConfigLecture struct {
	Cle    string `gorm:"size:100;primaryKey"`
	Valeur string `gorm:"type:text"`
}

func (ConfigLecture) TableName() string { return "preferences.configuration_systeme" }

type CompteLecture struct {
	ID         uuid.UUID `gorm:"type:uuid;primaryKey"`
	ClientID   uuid.UUID `gorm:"type:uuid"`
	Solde      int64
	Statut     string `gorm:"size:20"`
	AgenceCode string `gorm:"size:20"`
}

func (CompteLecture) TableName() string { return "comptes.comptes_bancaires" }

type UtilisateurLecture struct {
	ID     uuid.UUID `gorm:"type:uuid;primaryKey"`
	Prenom string    `gorm:"size:100"`
	Nom    string    `gorm:"size:100"`
}

func (UtilisateurLecture) TableName() string { return "auth.utilisateurs" }

// ─── Formes échangées ───────────────────────────────────────────────────────

type DetailDemande struct {
	Demande DemandeCredit `json:"demande"`
	Votes   []VoteComite  `json:"votes"`
}
