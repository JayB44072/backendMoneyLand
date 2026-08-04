package main

import (
	"time"

	"github.com/google/uuid"

	"github.com/moneyland/mymofi/shared/organisation"
)

// TypeActeur sépare les deux populations du système.
//
// Un CLIENT s'authentifie avec un code PIN uniquement — pas de mot de passe.
// Le PERSONNEL s'authentifie avec un mot de passe.
type TypeActeur string

const (
	ActeurClient    TypeActeur = "client"
	ActeurPersonnel TypeActeur = "personnel"
)

// Utilisateur porte l'identité de connexion. Les données biométriques
// (empreinte, Face ID) restent sur l'appareil du client : seul le drapeau
// d'activation est stocké ici.
type Utilisateur struct {
	ID         uuid.UUID  `gorm:"type:uuid;primaryKey;default:gen_random_uuid()" json:"id"`
	Telephone  string     `gorm:"size:20;uniqueIndex;not null" json:"telephone"`
	Email      *string    `gorm:"size:150" json:"email"`
	TypeActeur TypeActeur `gorm:"size:20;not null;index" json:"typeActeur"`

	// Client uniquement
	CodePin          *string `gorm:"size:255" json:"-"`
	EmpreinteActivee bool    `gorm:"not null;default:false" json:"empreinteActivee"`
	FaceIDActive     bool    `gorm:"not null;default:false" json:"faceIdActive"`

	// Personnel uniquement
	MotDePasse *string            `gorm:"size:255" json:"-"`
	Role       *organisation.Role `gorm:"size:40;index" json:"role"`

	// Identité affichée — dupliquée depuis comptes.clients pour le personnel,
	// qui n'a pas de fiche client.
	Prenom string `gorm:"size:100" json:"prenom"`
	Nom    string `gorm:"size:100" json:"nom"`

	AgenceCode        string     `gorm:"size:20;not null;index" json:"agenceCode"`
	Actif             bool       `gorm:"not null;default:true" json:"actif"`
	DerniereConnexion *time.Time `json:"derniereConnexion"`

	// Verrouillage après tentatives échouées — protection contre le bourrage.
	TentativesEchouees int        `gorm:"not null;default:0" json:"-"`
	BloqueJusqua       *time.Time `json:"-"`

	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (Utilisateur) TableName() string { return "auth.utilisateurs" }

// NomComplet est la forme affichée dans les deux applications.
func (u Utilisateur) NomComplet() string {
	return u.Prenom + " " + u.Nom
}

// EstBloque indique si le compte est temporairement verrouillé.
func (u Utilisateur) EstBloque() bool {
	return u.BloqueJusqua != nil && u.BloqueJusqua.After(time.Now())
}

// Session conserve les jetons émis, afin de pouvoir les révoquer.
type Session struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
	UtilisateurID uuid.UUID `gorm:"type:uuid;not null;index"`
	TokenJWT      string    `gorm:"type:text;not null"`
	Appareil      string    `gorm:"size:255"`
	IP            string    `gorm:"size:45"`
	Revoquee      bool      `gorm:"not null;default:false;index"`
	ExpireLe      time.Time `gorm:"not null;index"`
	CreatedAt     time.Time
}

func (Session) TableName() string { return "auth.sessions" }

// TokenReinitialisation sert au parcours « mot de passe oublié ».
type TokenReinitialisation struct {
	ID            uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
	UtilisateurID uuid.UUID `gorm:"type:uuid;not null;index"`
	Token         string    `gorm:"size:255;not null;uniqueIndex"`
	ExpireLe      time.Time `gorm:"not null"`
	Utilise       bool      `gorm:"not null;default:false"`
	CreatedAt     time.Time
}

func (TokenReinitialisation) TableName() string { return "auth.tokens_reinitialisation" }

// ─── Formes échangées avec les applications ─────────────────────────────────

// UtilisateurPublic est ce que les applications reçoivent : ni mot de passe,
// ni code PIN, ni compteur de tentatives.
type UtilisateurPublic struct {
	ID         uuid.UUID          `json:"id"`
	Telephone  string             `json:"telephone"`
	Email      *string            `json:"email"`
	NomComplet string             `json:"nomComplet"`
	Role       *organisation.Role `json:"role"`
	AgenceCode string             `json:"agenceCode"`
	Actif      bool               `json:"actif"`
}

func versPublic(u Utilisateur) UtilisateurPublic {
	return UtilisateurPublic{
		ID:         u.ID,
		Telephone:  u.Telephone,
		Email:      u.Email,
		NomComplet: u.NomComplet(),
		Role:       u.Role,
		AgenceCode: u.AgenceCode,
		Actif:      u.Actif,
	}
}

// ReponseConnexion est le contrat attendu par le desktop et le mobile.
type ReponseConnexion struct {
	Token       string            `json:"token"`
	Utilisateur UtilisateurPublic `json:"utilisateur"`
	ExpireLe    string            `json:"expireLe"`
}
