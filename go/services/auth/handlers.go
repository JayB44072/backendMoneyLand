package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/moneyland/mymofi/shared/audit"
	"github.com/moneyland/mymofi/shared/jwtauth"
	"github.com/moneyland/mymofi/shared/notification"
	"github.com/moneyland/mymofi/shared/organisation"
	"github.com/moneyland/mymofi/shared/response"
)

const (
	coutBcrypt          = 12
	maxTentatives       = 5
	dureeBlocage        = 15 * time.Minute
	messageIdentifiants = "Identifiant ou mot de passe incorrect"
	messagePinIncorrect = "Numéro de téléphone ou code PIN incorrect"
)

type Serveur struct {
	db *gorm.DB
}

// normaliserTelephone ne garde que les chiffres : l'utilisateur peut saisir
// « 6 72 39 59 29 », « +237672395929 » ou « 672-39-59-29 ».
func normaliserTelephone(t string) string {
	var b strings.Builder
	for _, r := range t {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	s := b.String()
	// Retire l'indicatif pays camerounais s'il est présent.
	if len(s) > 9 && strings.HasPrefix(s, "237") {
		s = s[3:]
	}
	return s
}

// ─── Connexion du personnel (mot de passe) ──────────────────────────────────

type requeteConnexionPersonnel struct {
	// Numéro de téléphone ou adresse email — l'agent utilise ce qu'il préfère.
	Identifiant string `json:"identifiant" binding:"required"`
	MotDePasse  string `json:"motDePasse" binding:"required"`
	// Agence sélectionnée à l'écran de connexion. Sert uniquement à vérifier
	// que l'agent se connecte depuis le bon poste — elle ne détermine jamais
	// ses droits, qui viennent de sa fiche en base.
	AgenceCode string `json:"agenceCode"`
}

func (s *Serveur) connexionPersonnel(c *gin.Context) {
	var req requeteConnexionPersonnel
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c,
			"Renseignez votre numéro de téléphone ou votre email, et votre mot de passe",
			"CHAMPS_MANQUANTS")
		return
	}

	identifiant := strings.TrimSpace(req.Identifiant)

	// Un identifiant contenant « @ » est traité comme une adresse email,
	// sinon comme un numéro de téléphone.
	requeteRecherche := s.db.Where("type_acteur = ?", ActeurPersonnel)
	if strings.Contains(identifiant, "@") {
		requeteRecherche = requeteRecherche.Where("LOWER(email) = ?", strings.ToLower(identifiant))
	} else {
		requeteRecherche = requeteRecherche.Where("telephone = ?", normaliserTelephone(identifiant))
	}

	var u Utilisateur
	err := requeteRecherche.First(&u).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// Même message que pour un mot de passe faux : ne pas révéler quels
		// numéros ou adresses existent en base.
		response.Erreur(c, 401, messageIdentifiants, "IDENTIFIANTS_INVALIDES")
		return
	}
	if err != nil {
		response.Interne(c, err, "connexionPersonnel/lookup")
		return
	}

	if !u.Actif {
		response.Erreur(c, 403, "Votre compte a été désactivé. Contactez la Direction Générale.", "COMPTE_DESACTIVE")
		return
	}

	if u.EstBloque() {
		minutes := int(time.Until(*u.BloqueJusqua).Minutes()) + 1
		response.Erreur(c, 429,
			"Trop de tentatives échouées. Réessayez dans "+pluriel(minutes, "minute")+".", "COMPTE_BLOQUE")
		return
	}

	if u.MotDePasse == nil || bcrypt.CompareHashAndPassword([]byte(*u.MotDePasse), []byte(req.MotDePasse)) != nil {
		s.enregistrerEchec(&u)
		response.Erreur(c, 401, messageIdentifiants, "IDENTIFIANTS_INVALIDES")
		return
	}

	if u.Role == nil {
		response.Erreur(c, 403, "Aucun rôle ne vous a été attribué. Contactez la Direction Générale.", "ROLE_MANQUANT")
		return
	}

	// L'agence choisie à l'écran de connexion doit correspondre à celle de la
	// fiche : sans ce contrôle, n'importe qui pourrait se déclarer d'une autre
	// agence. La Direction Générale et le comité général interviennent sur tout
	// le réseau et ne sont donc pas soumis à cette restriction.
	if req.AgenceCode != "" && req.AgenceCode != u.AgenceCode && !organisation.RoleReseau(*u.Role) {
		nom := u.AgenceCode
		if agence, ok := organisation.AgenceParCode(u.AgenceCode); ok {
			nom = agence.Nom
		}
		response.Erreur(c, 403,
			"Vous n'êtes pas rattaché à cette agence. Votre agence est : "+nom+".",
			"AGENCE_NON_AUTORISEE")
		return
	}

	s.finaliserConnexion(c, u, *u.Role)
}

// ─── Inscription client (mobile) ────────────────────────────────────────────

type requeteInscriptionClient struct {
	Prenom        string `json:"prenom" binding:"required,min=2,max=100"`
	Nom           string `json:"nom" binding:"required,min=2,max=100"`
	Telephone     string `json:"telephone" binding:"required"`
	DateNaissance string `json:"dateNaissance" binding:"required"`
	// Facultatif : un client sans adresse email peut s'inscrire.
	Email      string `json:"email" binding:"omitempty,email"`
	CodePin    string `json:"codePin" binding:"required,len=4,numeric"`
	AgenceCode string `json:"agenceCode" binding:"required"`
}

// inscriptionClient crée l'identité de connexion d'un client depuis l'app
// mobile. Le compte bancaire, lui, suit son propre circuit : guichetière puis
// chef d'agence.
func (s *Serveur) inscriptionClient(c *gin.Context) {
	var req requeteInscriptionClient
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c,
			"Vérifiez vos informations : le code PIN doit contenir 4 chiffres et l'email, s'il est renseigné, doit être valide",
			"CHAMPS_INVALIDES")
		return
	}

	if !organisation.CodeAgenceValide(req.AgenceCode) {
		response.Invalide(c, "Sélectionnez votre agence MoneyLand", "AGENCE_INVALIDE")
		return
	}

	tel := normaliserTelephone(req.Telephone)
	if len(tel) < 9 {
		response.Invalide(c, "Le numéro de téléphone est invalide", "TELEPHONE_INVALIDE")
		return
	}

	dateNaissance, err := time.Parse("02/01/2006", strings.TrimSpace(req.DateNaissance))
	if err != nil {
		dateNaissance, err = time.Parse("2006-01-02", strings.TrimSpace(req.DateNaissance))
	}
	if err != nil {
		response.Invalide(c, "La date de naissance doit etre valide", "DATE_NAISSANCE_INVALIDE")
		return
	}
	var existant Utilisateur
	err = s.db.Where("telephone = ?", tel).First(&existant).Error
	if err == nil {
		response.Erreur(c, 409,
			"Un compte existe déjà avec ce numéro. Connectez-vous ou utilisez « PIN oublié ».",
			"TELEPHONE_DEJA_UTILISE")
		return
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		response.Interne(c, err, "inscriptionClient/lookup")
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.CodePin), coutBcrypt)
	if err != nil {
		response.Interne(c, err, "inscriptionClient/bcrypt")
		return
	}
	pin := string(hash)

	u := Utilisateur{
		Telephone:     tel,
		TypeActeur:    ActeurClient,
		CodePin:       &pin,
		Prenom:        req.Prenom,
		Nom:           req.Nom,
		DateNaissance: &dateNaissance,
		AgenceCode:    req.AgenceCode,
		Actif:         true,
	}
	if e := strings.TrimSpace(req.Email); e != "" {
		u.Email = &e
	}

	err = s.db.Transaction(func(tx *gorm.DB) error {
		racine, err := prochainerRacine(tx)
		if err != nil {
			return err
		}
		u.Racine = racine
		numeroSocietaire, err := prochainNumeroSocietaire(tx, req.AgenceCode)
		if err != nil {
			return err
		}
		u.NumeroSocietaire = &numeroSocietaire
		if err := tx.Create(&u).Error; err != nil {
			return err
		}
		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    u.ID,
			Action:           "inscription_client",
			SchemaCible:      "auth",
			TableCible:       "utilisateurs",
			EnregistrementID: &u.ID,
			Details:          map[string]any{"telephone": tel, "agence": req.AgenceCode},
			IP:               c.ClientIP(),
			AgenceCode:       req.AgenceCode,
		})
		return audit.AFileDattente(tx, req.AgenceCode, "auth", "utilisateurs",
			audit.OpInsert, u.ID, versPublic(u))
	})
	if err != nil {
		response.Interne(c, err, "inscriptionClient/create")
		return
	}

	// Inscrit = connecté : pas d'étape supplémentaire sur mobile.
	s.finaliserConnexion(c, u, organisation.RoleClient)
}

// ─── Connexion client (code PIN) ────────────────────────────────────────────

type requeteConnexionClient struct {
	Telephone string `json:"telephone" binding:"required"`
	CodePin   string `json:"codePin" binding:"required"`
}

func (s *Serveur) connexionClient(c *gin.Context) {
	var req requeteConnexionClient
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Renseignez votre numéro de téléphone et votre code PIN", "CHAMPS_MANQUANTS")
		return
	}

	tel := normaliserTelephone(req.Telephone)

	var u Utilisateur
	err := s.db.Where("telephone = ? AND type_acteur = ?", tel, ActeurClient).First(&u).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		response.Erreur(c, 401, "Numéro de téléphone ou code PIN incorrect", "IDENTIFIANTS_INVALIDES")
		return
	}
	if err != nil {
		response.Interne(c, err, "connexionClient/lookup")
		return
	}

	if !u.Actif {
		response.Erreur(c, 403, "Votre compte a été suspendu. Rapprochez-vous de votre agence.", "COMPTE_DESACTIVE")
		return
	}

	if u.EstBloque() {
		minutes := int(time.Until(*u.BloqueJusqua).Minutes()) + 1
		response.Erreur(c, 429,
			"Trop de tentatives échouées. Réessayez dans "+pluriel(minutes, "minute")+".", "COMPTE_BLOQUE")
		return
	}

	if u.CodePin == nil || bcrypt.CompareHashAndPassword([]byte(*u.CodePin), []byte(req.CodePin)) != nil {
		s.enregistrerEchec(&u)
		response.Erreur(c, 401, messagePinIncorrect, "IDENTIFIANTS_INVALIDES")
		return
	}

	s.finaliserConnexion(c, u, organisation.RoleClient)
}

// finaliserConnexion émet le jeton, enregistre la session et journalise.
func (s *Serveur) finaliserConnexion(c *gin.Context, u Utilisateur, role organisation.Role) {
	token, expire, err := jwtauth.Generer(u.ID, role, u.AgenceCode)
	if err != nil {
		response.Interne(c, err, "finaliserConnexion/jwt")
		return
	}

	// Le jeton d'accès ne vit que trente minutes ; celui-ci porte la session
	// de la journée et sera échangé contre un nouveau à chaque rafraîchissement.
	clairRafraichissement, empreinteRafraichissement, err := genererJetonRafraichissement()
	if err != nil {
		response.Interne(c, err, "finaliserConnexion/refresh")
		return
	}
	expireRafraichissement := time.Now().Add(jwtauth.DureeRafraichissement)

	maintenant := time.Now()
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&Utilisateur{}).Where("id = ?", u.ID).Updates(map[string]any{
			"derniere_connexion":  maintenant,
			"tentatives_echouees": 0,
			"bloque_jusqua":       nil,
		}).Error; err != nil {
			return err
		}

		if err := tx.Create(&Session{
			UtilisateurID:            u.ID,
			TokenJWT:                 token,
			JetonRafraichissement:    &empreinteRafraichissement,
			RafraichissementExpireLe: &expireRafraichissement,
			Appareil:                 c.GetHeader("User-Agent"),
			IP:                       c.ClientIP(),
			ExpireLe:                 expire,
		}).Error; err != nil {
			return err
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID: u.ID,
			Action:        audit.ActionConnexion,
			SchemaCible:   "auth",
			TableCible:    "utilisateurs",
			Details:       map[string]any{"role": role, "typeActeur": u.TypeActeur},
			IP:            c.ClientIP(),
			AgenceCode:    u.AgenceCode,
		})
		return nil
	})
	if err != nil {
		response.Interne(c, err, "finaliserConnexion/session")
		return
	}

	u.Role = &role
	public := versPublic(u)
	if u.TypeActeur == ActeurClient {
		s.enrichirQualite(&public)
	}
	response.OK(c, ReponseConnexion{
		Token:                 token,
		JetonRafraichissement: clairRafraichissement,
		Utilisateur:           public,
		ExpireLe:              expire.Format(time.RFC3339),
	})
}

// enregistrerEchec incrémente le compteur et bloque au-delà du seuil.
func (s *Serveur) enregistrerEchec(u *Utilisateur) {
	u.TentativesEchouees++

	maj := map[string]any{"tentatives_echouees": u.TentativesEchouees}
	if u.TentativesEchouees >= maxTentatives {
		blocage := time.Now().Add(dureeBlocage)
		maj["bloque_jusqua"] = blocage
		maj["tentatives_echouees"] = 0
	}

	s.db.Model(&Utilisateur{}).Where("id = ?", u.ID).Updates(maj)
}

func pluriel(n int, mot string) string {
	// Le nombre reçu est toujours restitué tel quel : forcer « 1 » quand n vaut
	// 0 afficherait « Réessayez dans 1 minute » à un agent qui peut déjà se
	// reconnecter.
	if n <= 1 {
		return itoa(n) + " " + mot
	}
	return itoa(n) + " " + mot + "s"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var chiffres []byte
	for n > 0 {
		chiffres = append([]byte{byte('0' + n%10)}, chiffres...)
		n /= 10
	}
	return string(chiffres)
}

// ─── Déconnexion ────────────────────────────────────────────────────────────

func (s *Serveur) deconnexion(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)
	if claims == nil {
		response.Erreur(c, 401, "Authentification requise", "NON_AUTHENTIFIE")
		return
	}

	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&Session{}).
			Where("utilisateur_id = ? AND revoquee = false", claims.UtilisateurID).
			Update("revoquee", true).Error; err != nil {
			return err
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID: claims.UtilisateurID,
			Action:        audit.ActionDeconnexion,
			SchemaCible:   "auth",
			TableCible:    "sessions",
			IP:            c.ClientIP(),
			AgenceCode:    claims.AgenceCode,
		})
		return nil
	})
	if err != nil {
		response.Interne(c, err, "deconnexion")
		return
	}

	response.OK(c, gin.H{"message": "Déconnexion réussie"})
}

// ─── Profil de l'utilisateur connecté ───────────────────────────────────────

func (s *Serveur) moi(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	var u Utilisateur
	if err := s.db.First(&u, "id = ?", claims.UtilisateurID).Error; err != nil {
		response.Introuvable(c, "Utilisateur introuvable")
		return
	}

	public := versPublic(u)
	if u.TypeActeur == ActeurClient {
		s.enrichirQualite(&public)
	}
	response.OK(c, public)
}

// ─── Gestion du personnel (Direction Générale et chefs d'agence) ────────────

type requeteCreationPersonnel struct {
	Prenom     string `json:"prenom" binding:"required,min=2,max=100"`
	Nom        string `json:"nom" binding:"required,min=2,max=100"`
	Telephone  string `json:"telephone" binding:"required"`
	Email      string `json:"email"`
	Role       string `json:"role" binding:"required"`
	AgenceCode string `json:"agenceCode" binding:"required"`
}

func (s *Serveur) creerPersonnel(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	var req requeteCreationPersonnel
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Tous les champs obligatoires doivent être renseignés", "CHAMPS_MANQUANTS")
		return
	}

	if !organisation.RoleValide(req.Role) || organisation.Role(req.Role) == organisation.RoleClient {
		response.Invalide(c, "Le rôle indiqué n'existe pas", "ROLE_INVALIDE")
		return
	}
	if !organisation.CodeAgenceValide(req.AgenceCode) {
		response.Invalide(c, "L'agence indiquée n'existe pas dans le réseau", "AGENCE_INVALIDE")
		return
	}

	// Un chef d'agence ne recrute que pour sa propre agence.
	if claims.Role != organisation.RoleDirectionGenerale && req.AgenceCode != claims.AgenceCode {
		response.Erreur(c, 403, "Vous ne pouvez créer du personnel que pour votre agence", "AGENCE_NON_AUTORISEE")
		return
	}

	tel := normaliserTelephone(req.Telephone)
	if len(tel) < 9 {
		response.Invalide(c, "Le numéro de téléphone est invalide", "TELEPHONE_INVALIDE")
		return
	}

	var existant int64
	s.db.Model(&Utilisateur{}).Where("telephone = ?", tel).Count(&existant)
	if existant > 0 {
		response.Invalide(c, "Ce numéro de téléphone est déjà enregistré", "TELEPHONE_EXISTANT")
		return
	}

	// Mot de passe temporaire communiqué par SMS ; à changer à la 1re connexion.
	motDePasseTemp := genererMotDePasseTemporaire()
	hash, err := bcrypt.GenerateFromPassword([]byte(motDePasseTemp), coutBcrypt)
	if err != nil {
		response.Interne(c, err, "creerPersonnel/bcrypt")
		return
	}

	hashStr := string(hash)
	role := organisation.Role(req.Role)
	var email *string
	if req.Email != "" {
		email = &req.Email
	}

	u := Utilisateur{
		Telephone:  tel,
		Email:      email,
		TypeActeur: ActeurPersonnel,
		MotDePasse: &hashStr,
		Role:       &role,
		Prenom:     req.Prenom,
		Nom:        req.Nom,
		AgenceCode: req.AgenceCode,
		Actif:      true,
	}

	err = s.db.Transaction(func(tx *gorm.DB) error {
		racine, err := prochainerRacine(tx)
		if err != nil {
			return err
		}
		u.Racine = racine
		if err := tx.Create(&u).Error; err != nil {
			return err
		}
		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           audit.ActionCreationPersonnel,
			SchemaCible:      "auth",
			TableCible:       "utilisateurs",
			EnregistrementID: &u.ID,
			Details:          map[string]any{"role": req.Role, "agence": req.AgenceCode},
			IP:               c.ClientIP(),
			AgenceCode:       claims.AgenceCode,
		})
		return nil
	})
	if err != nil {
		response.Interne(c, err, "creerPersonnel/create")
		return
	}

	// TODO: envoyer le mot de passe temporaire par SMS via le service Notifications.
	response.Cree(c, gin.H{
		"utilisateur":          versPublic(u),
		"motDePasseTemporaire": motDePasseTemp,
	})
}

func (s *Serveur) listerPersonnel(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	q := s.db.Where("type_acteur = ?", ActeurPersonnel)

	// Seule la DG voit tout le réseau ; les autres restent sur leur agence.
	if claims.Role != organisation.RoleDirectionGenerale {
		q = q.Where("agence_code = ?", claims.AgenceCode)
	} else if filtre := c.Query("agenceCode"); filtre != "" {
		q = q.Where("agence_code = ?", filtre)
	}

	var utilisateurs []Utilisateur
	if err := q.Order("nom, prenom").Find(&utilisateurs).Error; err != nil {
		response.Interne(c, err, "listerPersonnel")
		return
	}

	sortie := make([]UtilisateurPublic, 0, len(utilisateurs))
	for _, u := range utilisateurs {
		sortie = append(sortie, versPublic(u))
	}
	response.OK(c, sortie)
}

type requeteStatutPersonnel struct {
	Actif *bool `json:"actif" binding:"required"`
}

func (s *Serveur) modifierStatutPersonnel(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteStatutPersonnel
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Le statut est requis", "CHAMPS_MANQUANTS")
		return
	}

	if id == claims.UtilisateurID {
		response.Invalide(c, "Vous ne pouvez pas désactiver votre propre compte", "AUTO_DESACTIVATION")
		return
	}

	var u Utilisateur
	if err := s.db.First(&u, "id = ? AND type_acteur = ?", id, ActeurPersonnel).Error; err != nil {
		response.Introuvable(c, "Membre du personnel introuvable")
		return
	}

	if claims.Role != organisation.RoleDirectionGenerale && u.AgenceCode != claims.AgenceCode {
		response.Erreur(c, 403, "Ce membre n'appartient pas à votre agence", "AGENCE_NON_AUTORISEE")
		return
	}

	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&Utilisateur{}).Where("id = ?", id).Update("actif", *req.Actif).Error; err != nil {
			return err
		}
		// Désactiver quelqu'un doit couper ses sessions en cours.
		if !*req.Actif {
			if err := tx.Model(&Session{}).
				Where("utilisateur_id = ? AND revoquee = false", id).
				Update("revoquee", true).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		response.Interne(c, err, "modifierStatutPersonnel")
		return
	}

	u.Actif = *req.Actif
	response.OK(c, versPublic(u))
}

// ─── Modifier un membre du personnel ────────────────────────────────────────

type requeteModificationPersonnel struct {
	Prenom     *string `json:"prenom"`
	Nom        *string `json:"nom"`
	Telephone  *string `json:"telephone"`
	Email      *string `json:"email"`
	Role       *string `json:"role"`
	AgenceCode *string `json:"agenceCode"`
	Notifier   *bool   `json:"notifier"`
}

func (s *Serveur) modifierPersonnel(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteModificationPersonnel
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Données invalides", "CHAMPS_INVALIDES")
		return
	}

	var u Utilisateur
	if err := s.db.First(&u, "id = ? AND type_acteur = ?", id, ActeurPersonnel).Error; err != nil {
		response.Introuvable(c, "Membre du personnel introuvable")
		return
	}

	if claims.Role != organisation.RoleDirectionGenerale && u.AgenceCode != claims.AgenceCode {
		response.Erreur(c, 403, "Ce membre n'appartient pas à votre agence", "AGENCE_NON_AUTORISEE")
		return
	}

	modifications := map[string]any{}

	if req.Prenom != nil && *req.Prenom != "" {
		u.Prenom = *req.Prenom
		modifications["prenom"] = *req.Prenom
	}
	if req.Nom != nil && *req.Nom != "" {
		u.Nom = *req.Nom
		modifications["nom"] = *req.Nom
	}
	if req.Telephone != nil {
		tel := normaliserTelephone(*req.Telephone)
		if len(tel) < 9 {
			response.Invalide(c, "Le numéro de téléphone est invalide", "TELEPHONE_INVALIDE")
			return
		}
		var existant int64
		s.db.Model(&Utilisateur{}).Where("telephone = ? AND id != ?", tel, id).Count(&existant)
		if existant > 0 {
			response.Invalide(c, "Ce numéro de téléphone est déjà utilisé", "TELEPHONE_EXISTANT")
			return
		}
		u.Telephone = tel
		modifications["telephone"] = tel
	}
	if req.Email != nil {
		if *req.Email == "" {
			u.Email = nil
		} else {
			u.Email = req.Email
		}
		modifications["email"] = *req.Email
	}
	if req.Role != nil {
		if !organisation.RoleValide(*req.Role) || organisation.Role(*req.Role) == organisation.RoleClient {
			response.Invalide(c, "Le rôle indiqué n'existe pas", "ROLE_INVALIDE")
			return
		}
		if claims.Role != organisation.RoleDirectionGenerale {
			response.Erreur(c, 403, "Seule la Direction Générale peut changer un rôle", "NON_AUTORISE")
			return
		}
		role := organisation.Role(*req.Role)
		u.Role = &role
		modifications["role"] = *req.Role
	}
	if req.AgenceCode != nil {
		if !organisation.CodeAgenceValide(*req.AgenceCode) {
			response.Invalide(c, "L'agence indiquée n'existe pas", "AGENCE_INVALIDE")
			return
		}
		if claims.Role != organisation.RoleDirectionGenerale {
			response.Erreur(c, 403, "Seule la Direction Générale peut transférer un agent", "NON_AUTORISE")
			return
		}
		modifications["ancienneAgence"] = u.AgenceCode
		u.AgenceCode = *req.AgenceCode
		modifications["agenceCode"] = *req.AgenceCode
	}

	if len(modifications) == 0 {
		response.OK(c, versPublic(u))
		return
	}

	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(&u).Error; err != nil {
			return err
		}
		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           audit.ActionModificationPersonnel,
			SchemaCible:      "auth",
			TableCible:       "utilisateurs",
			EnregistrementID: &u.ID,
			Details:          modifications,
			IP:               c.ClientIP(),
			AgenceCode:       claims.AgenceCode,
		})
		return nil
	})
	if err != nil {
		response.Interne(c, err, "modifierPersonnel")
		return
	}

	auteur := s.nomUtilisateur(claims.UtilisateurID)
	notifier := req.Notifier == nil || *req.Notifier
	if notifier {
		notification.Envoyer(notification.Notification{
			UtilisateurID: u.ID,
			Titre:         "Profil modifié",
			Message:       "Votre profil a été mis à jour par " + auteur + ".",
			Type:          notification.TypeInformation,
		})
	}

	if claims.Role != organisation.RoleDirectionGenerale {
		s.notifierDG(claims, "Modification de personnel",
			auteur+" a modifié le profil de "+u.NomComplet()+".")
	}

	response.OK(c, versPublic(u))
}

// ─── Supprimer un membre du personnel ───────────────────────────────────────

type requeteSuppressionPersonnel struct {
	Motif    string `json:"motif" binding:"required,min=5"`
	Notifier *bool  `json:"notifier"`
}

func (s *Serveur) supprimerPersonnel(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteSuppressionPersonnel
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Un motif de suppression est obligatoire (5 caractères minimum)", "MOTIF_REQUIS")
		return
	}

	if id == claims.UtilisateurID {
		response.Invalide(c, "Vous ne pouvez pas supprimer votre propre compte", "AUTO_SUPPRESSION")
		return
	}

	var u Utilisateur
	if err := s.db.First(&u, "id = ? AND type_acteur = ?", id, ActeurPersonnel).Error; err != nil {
		response.Introuvable(c, "Membre du personnel introuvable")
		return
	}

	if claims.Role != organisation.RoleDirectionGenerale && u.AgenceCode != claims.AgenceCode {
		response.Erreur(c, 403, "Ce membre n'appartient pas à votre agence", "AGENCE_NON_AUTORISEE")
		return
	}

	nomComplet := u.NomComplet()
	userID := u.ID

	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&Session{}).
			Where("utilisateur_id = ? AND revoquee = false", id).
			Update("revoquee", true).Error; err != nil {
			return err
		}
		if err := tx.Where("utilisateur_id = ?", id).Delete(&TokenReinitialisation{}).Error; err != nil {
			return err
		}
		if err := tx.Delete(&u).Error; err != nil {
			return err
		}
		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           audit.ActionSuppressionPersonnel,
			SchemaCible:      "auth",
			TableCible:       "utilisateurs",
			EnregistrementID: &userID,
			Details:          map[string]any{"motif": req.Motif, "nom": nomComplet},
			IP:               c.ClientIP(),
			AgenceCode:       claims.AgenceCode,
		})
		return nil
	})
	if err != nil {
		response.Interne(c, err, "supprimerPersonnel")
		return
	}

	auteur := s.nomUtilisateur(claims.UtilisateurID)
	notifier := req.Notifier == nil || *req.Notifier
	if notifier {
		notification.Envoyer(notification.Notification{
			UtilisateurID: userID,
			Titre:         "Compte supprimé",
			Message:       "Votre compte a été supprimé par " + auteur + ". Motif : " + req.Motif,
			Type:          notification.TypeSecurite,
		})
	}

	if claims.Role != organisation.RoleDirectionGenerale {
		s.notifierDG(claims, "Suppression de personnel",
			auteur+" a supprimé le compte de "+nomComplet+". Motif : "+req.Motif)
	}

	response.OK(c, gin.H{"message": "Membre supprimé"})
}

// ─── Bloquer un membre du personnel pour une période ────────────────────────

type requeteBlocagePersonnel struct {
	Motif       string `json:"motif" binding:"required,min=5"`
	DureeHeures int    `json:"dureeHeures" binding:"required,min=1"`
	Notifier    *bool  `json:"notifier"`
}

func (s *Serveur) bloquerPersonnel(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteBlocagePersonnel
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Motif et durée de blocage requis", "CHAMPS_MANQUANTS")
		return
	}

	if id == claims.UtilisateurID {
		response.Invalide(c, "Vous ne pouvez pas bloquer votre propre compte", "AUTO_BLOCAGE")
		return
	}

	var u Utilisateur
	if err := s.db.First(&u, "id = ? AND type_acteur = ?", id, ActeurPersonnel).Error; err != nil {
		response.Introuvable(c, "Membre du personnel introuvable")
		return
	}

	if claims.Role != organisation.RoleDirectionGenerale && u.AgenceCode != claims.AgenceCode {
		response.Erreur(c, 403, "Ce membre n'appartient pas à votre agence", "AGENCE_NON_AUTORISEE")
		return
	}

	finBlocage := time.Now().Add(time.Duration(req.DureeHeures) * time.Hour)
	u.BloqueJusqua = &finBlocage

	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&Utilisateur{}).Where("id = ?", id).
			Update("bloque_jusqua", finBlocage).Error; err != nil {
			return err
		}
		if err := tx.Model(&Session{}).
			Where("utilisateur_id = ? AND revoquee = false", id).
			Update("revoquee", true).Error; err != nil {
			return err
		}
		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           audit.ActionBlocagePersonnel,
			SchemaCible:      "auth",
			TableCible:       "utilisateurs",
			EnregistrementID: &u.ID,
			Details:          map[string]any{"motif": req.Motif, "dureeHeures": req.DureeHeures, "finBlocage": finBlocage},
			IP:               c.ClientIP(),
			AgenceCode:       claims.AgenceCode,
		})
		return nil
	})
	if err != nil {
		response.Interne(c, err, "bloquerPersonnel")
		return
	}

	auteur := s.nomUtilisateur(claims.UtilisateurID)
	duree := fmt.Sprintf("%d", req.DureeHeures)
	notifier := req.Notifier == nil || *req.Notifier
	if notifier {
		notification.Envoyer(notification.Notification{
			UtilisateurID: u.ID,
			Titre:         "Compte temporairement bloqué",
			Message:       "Votre compte a été bloqué par " + auteur + " pour " + duree + " heure(s). Motif : " + req.Motif,
			Type:          notification.TypeSecurite,
		})
	}

	if claims.Role != organisation.RoleDirectionGenerale {
		s.notifierDG(claims, "Blocage de personnel",
			auteur+" a bloqué "+u.NomComplet()+" pour "+duree+" heure(s). Motif : "+req.Motif)
	}

	response.OK(c, versPublic(u))
}

// listeIDsChefAgenceInterne est un endpoint service-à-service (pas de JWT).
// Il retourne les IDs des chefs d'agence et représentants pour une agence donnée.
// Protégé par X-Interne-Secret uniquement.
// listeIDsChefAgenceInterne retourne les IDs des chefs d'agence d'une agence,
// ou les IDs DG si role=direction_generale est passé (agenceCode ignoré dans ce cas).
func (s *Serveur) listeIDsChefAgenceInterne(c *gin.Context) {
	if c.GetHeader("X-Interne-Secret") != secretInterne() {
		c.JSON(403, gin.H{"erreur": "accès refusé"})
		return
	}

	role := c.Query("role")
	agenceCode := c.Query("agenceCode")

	var ids []uuid.UUID
	q := s.db.Model(&Utilisateur{}).Where("type_acteur = ? AND actif = true", ActeurPersonnel)

	switch {
	case role == string(organisation.RoleDirectionGenerale):
		q = q.Where("role = ?", organisation.RoleDirectionGenerale)

	case role != "":
		// Rôles explicites, séparés par des virgules. C'est ce qui permet de
		// prévenir les guichetières d'une agence quand un dossier arrive,
		// et pas seulement les chefs.
		if agenceCode == "" {
			c.JSON(400, gin.H{"erreur": "agenceCode requis"})
			return
		}
		roles := strings.Split(role, ",")
		valides := make([]string, 0, len(roles))
		for _, r := range roles {
			r = strings.TrimSpace(r)
			// Un rôle inconnu est ignoré plutôt que passé à la requête : il ne
			// correspondrait à personne, mais autant ne pas le laisser entrer.
			if organisation.RoleValide(r) {
				valides = append(valides, r)
			}
		}
		if len(valides) == 0 {
			c.JSON(400, gin.H{"erreur": "aucun rôle valide"})
			return
		}
		q = q.Where("agence_code = ? AND role IN ?", agenceCode, valides)

	default:
		if agenceCode == "" {
			c.JSON(400, gin.H{"erreur": "agenceCode requis"})
			return
		}
		q = q.Where("agence_code = ? AND role IN (?, ?)", agenceCode,
			organisation.RoleDirecteurAgence, organisation.RoleRepresentantDirecteur)
	}

	q.Pluck("id", &ids)
	c.JSON(200, gin.H{"ids": ids})
}

// verifierMotDePasse revérifie le secret de l'utilisateur connecté sans créer
// de nouvelle session. Utilisé avant toute action sensible : consultation d'un
// solde, virement, désactivation d'un client.
//
// Le secret n'est pas le même selon l'acteur : le personnel possède un mot de
// passe, le sociétaire un code PIN à quatre chiffres. L'appelant envoie l'un
// ou l'autre ; le contrôle porte sur le champ correspondant à son type. Sans
// cette distinction, un client ne pourrait jamais confirmer une action — il
// n'a pas de mot de passe à opposer.
func (s *Serveur) verifierMotDePasse(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	var req struct {
		MotDePasse string `json:"motDePasse"`
		CodePin    string `json:"codePin"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Secret requis", "SECRET_REQUIS")
		return
	}
	if req.MotDePasse == "" && req.CodePin == "" {
		response.Invalide(c, "Renseignez votre code secret", "SECRET_REQUIS")
		return
	}

	var u Utilisateur
	if err := s.db.First(&u, "id = ?", claims.UtilisateurID).Error; err != nil {
		response.Introuvable(c, "Utilisateur introuvable")
		return
	}

	// Un échec répété ici mène au même blocage qu'à la connexion : sans cela,
	// cet endpoint offrirait un moyen de forcer un code PIN sans limite.
	if u.EstBloque() {
		minutes := int(time.Until(*u.BloqueJusqua).Minutes()) + 1
		response.Erreur(c, 429,
			"Trop de tentatives échouées. Réessayez dans "+pluriel(minutes, "minute")+".",
			"COMPTE_BLOQUE")
		return
	}

	attendu, fourni, message := u.MotDePasse, req.MotDePasse, "Mot de passe incorrect"
	if u.TypeActeur == ActeurClient {
		attendu, fourni, message = u.CodePin, req.CodePin, "Code secret incorrect"
	}

	if attendu == nil || bcrypt.CompareHashAndPassword([]byte(*attendu), []byte(fourni)) != nil {
		s.enregistrerEchec(&u)
		response.Erreur(c, 401, message, "SECRET_INCORRECT")
		return
	}

	// Le compteur repart de zéro : une saisie correcte efface les tentatives
	// malheureuses qui l'ont précédée.
	s.db.Model(&Utilisateur{}).Where("id = ?", u.ID).
		Update("tentatives_echouees", 0)

	response.OK(c, gin.H{"valide": true})
}

// revelerCodePin renvoie le code PIN en clair d'un client à la Direction
// Générale.
//
// Le mot de passe est redemandé à chaque consultation, jamais mis en cache :
// un poste laissé ouvert ne doit pas suffire à lire les codes des sociétaires.
// Chaque lecture est journalisée, la consultation étant elle-même un acte
// sensible qui doit rester traçable.
func (s *Serveur) revelerCodePin(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req struct {
		MotDePasse string `json:"motDePasse" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Votre mot de passe est requis", "MOT_DE_PASSE_REQUIS")
		return
	}

	var demandeur Utilisateur
	if err := s.db.First(&demandeur, "id = ?", claims.UtilisateurID).Error; err != nil {
		response.Introuvable(c, "Utilisateur introuvable")
		return
	}
	if demandeur.MotDePasse == nil ||
		bcrypt.CompareHashAndPassword([]byte(*demandeur.MotDePasse), []byte(req.MotDePasse)) != nil {
		response.Erreur(c, 401, "Mot de passe incorrect", "MOT_DE_PASSE_INCORRECT")
		return
	}

	var client Utilisateur
	if err := s.db.First(&client, "id = ? AND type_acteur = ?", id, ActeurClient).Error; err != nil {
		response.Introuvable(c, "Client introuvable")
		return
	}

	if client.CodePinClair == nil || *client.CodePinClair == "" {
		response.Erreur(c, 404,
			"Le code PIN de ce client n'est pas conservé en clair. Il doit être réinitialisé pour être connu.",
			"PIN_INDISPONIBLE")
		return
	}

	eid := client.ID
	audit.Journaliser(s.db, audit.Entree{
		UtilisateurID:    claims.UtilisateurID,
		Action:           "client.consulter_code_pin",
		SchemaCible:      "auth",
		TableCible:       "utilisateurs",
		EnregistrementID: &eid,
		Details:          map[string]any{"client": client.NomComplet()},
		IP:               c.ClientIP(),
		AgenceCode:       claims.AgenceCode,
	})

	response.OK(c, gin.H{"codePin": *client.CodePinClair})
}

func secretInterne() string {
	if v := os.Getenv("INTERNE_SECRET"); v != "" {
		return v
	}
	return "mymofi-interne-dev"
}

func (s *Serveur) nomUtilisateur(id uuid.UUID) string {
	var u Utilisateur
	if err := s.db.Select("prenom, nom").First(&u, "id = ?", id).Error; err != nil {
		return "un administrateur"
	}
	return u.NomComplet()
}

// notifierDG envoie une notification à tous les membres de la Direction Générale.
func (s *Serveur) notifierDG(claims *jwtauth.Claims, titre, message string) {
	var dgs []Utilisateur
	s.db.Where("type_acteur = ? AND role = ? AND actif = true", ActeurPersonnel, organisation.RoleDirectionGenerale).
		Find(&dgs)
	for _, dg := range dgs {
		if dg.ID == claims.UtilisateurID {
			continue
		}
		notification.Envoyer(notification.Notification{
			UtilisateurID: dg.ID,
			Titre:         titre,
			Message:       message,
			Type:          notification.TypeSecurite,
		})
	}
}

// alphabetSansAmbiguite exclut O, 0, I, l et 1.
//
// Le mot de passe temporaire est dicté par téléphone ou recopié depuis un SMS :
// chaque confusion entre « O » et « 0 » se solde par un appel au support.
const alphabetSansAmbiguite = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

func genererMotDePasseTemporaire() string {
	const longueur = 10

	brut := make([]byte, longueur)
	if _, err := rand.Read(brut); err != nil {
		// Le générateur système est indisponible : on ne produit pas un secret
		// prévisible, on refuse. L'appelant traite l'erreur.
		panic("cannot read from crypto/rand: " + err.Error())
	}

	mdp := make([]byte, longueur)
	for i, b := range brut {
		mdp[i] = alphabetSansAmbiguite[int(b)%len(alphabetSansAmbiguite)]
	}
	return string(mdp)
}
