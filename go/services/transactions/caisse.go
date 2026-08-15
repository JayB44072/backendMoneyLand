package main

import (
	"time"

	"github.com/google/uuid"
)

// Gestion des caisses.
//
// Chaque caissière dispose de sa propre caisse dans son agence. Elle l'ouvre le
// matin en déclarant son fond de caisse, y encaisse et décaisse la journée,
// puis l'arrête le soir en comptant physiquement les espèces.
//
// L'écart entre le compté et le théorique est la mesure de contrôle : il doit
// être nul. Un écart non nul est enregistré tel quel — jamais corrigé
// silencieusement — et doit être justifié.

// Caisse est le poste d'encaissement d'une caissière.
//
// Une caissière, une caisse : c'est ce qui permet d'imputer un écart à une
// personne précise plutôt qu'à l'agence entière.
type Caisse struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	Libelle     string    `gorm:"size:100;not null" json:"libelle"`
	CaissiereID uuid.UUID `gorm:"type:uuid;uniqueIndex;not null" json:"caissiereId"`
	AgenceCode  string    `gorm:"size:20;not null;index" json:"agenceCode"`
	Active      bool      `gorm:"not null;default:true" json:"active"`

	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (Caisse) TableName() string { return "transactions.caisses" }

type StatutSession string

const (
	SessionOuverte StatutSession = "ouverte"
	SessionArretee StatutSession = "arretee"
	SessionValidee StatutSession = "validee"
)

// SessionCaisse est une journée de travail sur une caisse.
//
// Tous les montants sont en FCFA entiers. Les compteurs d'encaissement et de
// décaissement sont tenus au fil de l'eau : les recalculer à l'arrêté à partir
// du grand livre coûterait une agrégation sur toute la journée, et surtout
// masquerait une incohérence au lieu de la révéler.
type SessionCaisse struct {
	ID       uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	CaisseID uuid.UUID `gorm:"type:uuid;not null;index" json:"caisseId"`

	// Copie de la caissière au moment de l'ouverture : si la caisse change de
	// titulaire plus tard, l'historique reste imputable à la bonne personne.
	CaissiereID uuid.UUID `gorm:"type:uuid;not null;index" json:"caissiereId"`
	AgenceCode  string    `gorm:"size:20;not null;index" json:"agenceCode"`

	// Espèces présentes à l'ouverture, déclarées par la caissière.
	FondDeCaisse int64 `gorm:"not null" json:"fondDeCaisse"`

	TotalEncaisse  int64 `gorm:"not null;default:0" json:"totalEncaisse"`
	TotalDecaisse  int64 `gorm:"not null;default:0" json:"totalDecaisse"`
	NombreDepots   int   `gorm:"not null;default:0" json:"nombreDepots"`
	NombreRetraits int   `gorm:"not null;default:0" json:"nombreRetraits"`

	// Renseignés à l'arrêté.
	MontantCompte *int64  `json:"montantCompte"`
	Ecart         *int64  `json:"ecart"`
	Justification *string `gorm:"type:text" json:"justification"`

	Statut    StatutSession `gorm:"size:20;not null;default:'ouverte';index" json:"statut"`
	OuverteLe time.Time     `gorm:"not null" json:"ouverteLe"`
	ArreteeLe *time.Time    `json:"arreteeLe"`

	// Contrôle du chef d'agence.
	ValideePar  *uuid.UUID `gorm:"type:uuid" json:"valideePar"`
	ValideeLe   *time.Time `json:"valideeLe"`
	Observation *string    `gorm:"type:text" json:"observation"`

	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (SessionCaisse) TableName() string { return "transactions.sessions_caisse" }

// SoldeTheorique est ce que la caisse devrait contenir.
func (s SessionCaisse) SoldeTheorique() int64 {
	return s.FondDeCaisse + s.TotalEncaisse - s.TotalDecaisse
}

// EcartCalcule compare le comptage physique au théorique.
//
// Positif : il y a plus d'espèces que prévu (excédent).
// Négatif : il en manque (manquant).
func (s SessionCaisse) EcartCalcule(montantCompte int64) int64 {
	return montantCompte - s.SoldeTheorique()
}

// EcartToleré : en dessous, l'écart n'exige pas de justification écrite.
//
// Zéro : dans une microfinance qui manie des billets de 500 FCFA, un écart
// d'un seul franc signale une erreur de saisie ou de comptage. Le tolérer
// reviendrait à laisser passer les erreurs systématiques.
const EcartTolere int64 = 0

// ─── Formes échangées ────────────────────────────────────────────────────────

// EtatCaisse est ce que la caissière voit sur son écran.
type EtatCaisse struct {
	Caisse         Caisse         `json:"caisse"`
	Session        *SessionCaisse `json:"session"`
	SoldeTheorique int64          `json:"soldeTheorique"`
	// Vrai quand aucune session n'est ouverte : la caissière doit ouvrir avant
	// de pouvoir encaisser.
	DoitOuvrir bool `json:"doitOuvrir"`
}

// LigneControle est une session vue par le chef d'agence.
type LigneControle struct {
	Session        SessionCaisse `json:"session"`
	CaissiereNom   string        `json:"caissiereNom"`
	CaisseLibelle  string        `json:"caisseLibelle"`
	SoldeTheorique int64         `json:"soldeTheorique"`
}

// UtilisateurLecture reflète auth.utilisateurs en lecture seule.
type UtilisateurLecture struct {
	ID     uuid.UUID `gorm:"type:uuid;primaryKey"`
	Prenom string    `gorm:"size:100"`
	Nom    string    `gorm:"size:100"`
	Role   *string   `gorm:"size:40"`
}

func (UtilisateurLecture) TableName() string { return "auth.utilisateurs" }
