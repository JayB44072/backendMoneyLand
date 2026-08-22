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
	CodePinClair     *string `gorm:"size:20" json:"-"`
	EmpreinteActivee bool    `gorm:"not null;default:false" json:"empreinteActivee"`
	FaceIDActive     bool    `gorm:"not null;default:false" json:"faceIdActive"`

	// Personnel uniquement
	MotDePasse *string            `gorm:"size:255" json:"-"`
	Role       *organisation.Role `gorm:"size:40;index" json:"role"`

	// Identité affichée — dupliquée depuis comptes.clients pour le personnel,
	// qui n'a pas de fiche client.
	Prenom string `gorm:"size:100" json:"prenom"`
	Nom    string `gorm:"size:100" json:"nom"`
	Racine string `gorm:"size:20;uniqueIndex" json:"racine"`

	// NumeroSocietaire est l'identifiant attribué par MyMOFI à l'inscription
	// (ML-BSA-2026-0042). Il ne dit rien de la qualité de membre : celle-ci
	// dépend des parts sociales acquises, pas de l'ancienneté.
	NumeroSocietaire *string `gorm:"size:20;uniqueIndex" json:"numeroSocietaire"`

	// Niu — Numéro d'Identifiant Unique délivré par l'administration fiscale.
	// Il est saisi par le sociétaire, jamais généré : c'est une pièce d'État
	// exigée à l'ouverture, au même titre que la CNI.
	Niu *string `gorm:"size:30;index" json:"niu"`

	PhotoProfil   *string `gorm:"size:500" json:"photoProfil"`
	DateNaissance *time.Time `gorm:"type:date" json:"-"`
	LieuNaissance *string `gorm:"size:150" json:"lieuNaissance"`
	Nationalite   *string `gorm:"size:100" json:"nationalite"`
	Profession    *string `gorm:"size:150" json:"profession"`
	Adresse       *string `gorm:"size:255" json:"adresse"`
	VerifieIa     bool    `gorm:"not null;default:false" json:"verifieIa"`

	AgenceCode        string     `gorm:"size:20;not null;index" json:"agenceCode"`
	Actif             bool       `gorm:"not null;default:true" json:"actif"`
	DerniereConnexion *time.Time `json:"derniereConnexion"`

	// Verrouillage après tentatives échouées — protection contre le bourrage.
	TentativesEchouees int        `gorm:"not null;default:0" json:"-"`
	BloqueJusqua       *time.Time `json:"-"`

	// Restriction posée par une agence : le client garde l'accès à son compte
	// mais ne peut plus rien y faire. À ne pas confondre avec BloqueJusqua,
	// qui est un verrouillage automatique et total après échecs de connexion.
	LectureSeuleJusqua *time.Time `json:"lectureSeuleJusqua"`
	MotifRestriction   *string    `gorm:"type:text" json:"motifRestriction"`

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

// EnLectureSeule indique si le client est restreint aux consultations.
// La restriction s'éteint d'elle-même à l'échéance : aucune tâche de fond
// n'est nécessaire pour la lever.
func (u Utilisateur) EnLectureSeule() bool {
	return u.LectureSeuleJusqua != nil && u.LectureSeuleJusqua.After(time.Now())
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

	// Empreinte SHA-256 du jeton de rafraîchissement — jamais le jeton lui-même,
	// qui n'existe en clair que dans l'application cliente.
	JetonRafraichissement    *string    `gorm:"size:64;uniqueIndex"`
	RafraichissementExpireLe *time.Time `gorm:"index"`
	// Date de consommation : un jeton présenté deux fois trahit un vol.
	UtiliseLe *time.Time

	CreatedAt time.Time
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
	ID               uuid.UUID          `json:"id"`
	Telephone        string             `json:"telephone"`
	Email            *string            `json:"email"`
	NomComplet       string             `json:"nomComplet"`
	Prenom           string             `json:"prenom"`
	Nom              string             `json:"nom"`
	Role             *organisation.Role `json:"role"`
	AgenceCode       string             `json:"agenceCode"`
	Actif            bool               `json:"actif"`
	Racine           string             `json:"racine"`
	NumeroSocietaire *string            `json:"numeroSocietaire"`
	Niu              *string            `json:"niu"`
	PhotoProfil      *string            `json:"photoProfil"`
	DateNaissance    *string            `json:"dateNaissance"`
	CreatedAt        time.Time          `json:"createdAt"`

	// Parts sociales acquises et qualité qui en découle. Renseignées par
	// enrichirQualite : versPublic seul ne peut pas les connaître, elles vivent
	// dans le schéma cotisations.
	PartsSociales int64  `json:"partsSociales"`
	Qualite       string `json:"qualite"`

	// Restriction posée par l'agence. Le serveur refuse déjà toute écriture
	// pour un client restreint ; l'application a besoin de le savoir pour
	// désactiver les boutons plutôt que de laisser le sociétaire saisir une
	// opération entière avant de se voir opposer un refus.
	EnLectureSeule   bool    `json:"enLectureSeule"`
	MotifRestriction *string `json:"motifRestriction"`
}

func versPublic(u Utilisateur) UtilisateurPublic {
	var dateNaissanceStr *string
	if u.DateNaissance != nil {
		s := u.DateNaissance.Format("2006-01-02")
		dateNaissanceStr = &s
	}
	return UtilisateurPublic{
		ID:               u.ID,
		Telephone:        u.Telephone,
		Email:            u.Email,
		NomComplet:       u.NomComplet(),
		Prenom:           u.Prenom,
		Nom:              u.Nom,
		Role:             u.Role,
		AgenceCode:       u.AgenceCode,
		Actif:            u.Actif,
		Racine:           u.Racine,
		NumeroSocietaire: u.NumeroSocietaire,
		Niu:              u.Niu,
		PhotoProfil:      u.PhotoProfil,
		DateNaissance:    dateNaissanceStr,
		CreatedAt:        u.CreatedAt,
		EnLectureSeule:   u.EnLectureSeule(),
		MotifRestriction: u.MotifRestriction,
		// Par défaut usager : sans part sociale connue, on ne promet jamais la
		// qualité de membre. enrichirQualite corrige au besoin.
		Qualite: string(organisation.Qualite(0)),
	}
}

// ReponseConnexion est le contrat attendu par le desktop et le mobile.
type ReponseConnexion struct {
	Token string `json:"token"`
	// Échangé contre un nouveau jeton d'accès quand celui-ci expire, sans
	// redemander le code PIN ni le mot de passe.
	JetonRafraichissement string            `json:"jetonRafraichissement"`
	Utilisateur           UtilisateurPublic `json:"utilisateur"`
	ExpireLe              string            `json:"expireLe"`
}
