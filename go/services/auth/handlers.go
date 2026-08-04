package main

import (
	"crypto/rand"
	"errors"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"github.com/moneyland/mymofi/shared/audit"
	"github.com/moneyland/mymofi/shared/jwtauth"
	"github.com/moneyland/mymofi/shared/organisation"
	"github.com/moneyland/mymofi/shared/reponse"
)

const (
	coutBcrypt         = 12
	maxTentatives      = 5
	dureeBlocage       = 15 * time.Minute
	messageIdentifiants = "Identifiant ou mot de passe incorrect"
	messagePinIncorrect = "Code PIN incorrect"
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
		reponse.Invalide(c,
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
		reponse.Erreur(c, 401, messageIdentifiants, "IDENTIFIANTS_INVALIDES")
		return
	}
	if err != nil {
		reponse.Interne(c, err, "connexionPersonnel/lookup")
		return
	}

	if !u.Actif {
		reponse.Erreur(c, 403, "Votre compte a été désactivé. Contactez la Direction Générale.", "COMPTE_DESACTIVE")
		return
	}

	if u.EstBloque() {
		minutes := int(time.Until(*u.BloqueJusqua).Minutes()) + 1
		reponse.Erreur(c, 429,
			"Trop de tentatives échouées. Réessayez dans "+pluriel(minutes, "minute")+".", "COMPTE_BLOQUE")
		return
	}

	if u.MotDePasse == nil || bcrypt.CompareHashAndPassword([]byte(*u.MotDePasse), []byte(req.MotDePasse)) != nil {
		s.enregistrerEchec(&u)
		reponse.Erreur(c, 401, messageIdentifiants, "IDENTIFIANTS_INVALIDES")
		return
	}

	if u.Role == nil {
		reponse.Erreur(c, 403, "Aucun rôle ne vous a été attribué. Contactez la Direction Générale.", "ROLE_MANQUANT")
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
		reponse.Erreur(c, 403,
			"Vous n'êtes pas rattaché à cette agence. Votre agence est : "+nom+".",
			"AGENCE_NON_AUTORISEE")
		return
	}

	s.finaliserConnexion(c, u, *u.Role)
}

// ─── Inscription client (mobile) ────────────────────────────────────────────

type requeteInscriptionClient struct {
	Prenom    string `json:"prenom" binding:"required,min=2,max=100"`
	Nom       string `json:"nom" binding:"required,min=2,max=100"`
	Telephone string `json:"telephone" binding:"required"`
	// Facultatif : un client sans adresse email peut s'inscrire.
	Email      string `json:"email" binding:"omitempty,email"`
	CodePin    string `json:"codePin" binding:"required,len=6,numeric"`
	AgenceCode string `json:"agenceCode" binding:"required"`
}

// inscriptionClient crée l'identité de connexion d'un client depuis l'app
// mobile. Le compte bancaire, lui, suit son propre circuit : guichetière puis
// chef d'agence.
func (s *Serveur) inscriptionClient(c *gin.Context) {
	var req requeteInscriptionClient
	if err := c.ShouldBindJSON(&req); err != nil {
		reponse.Invalide(c,
			"Vérifiez vos informations : le code PIN doit contenir 6 chiffres et l'email, s'il est renseigné, doit être valide",
			"CHAMPS_INVALIDES")
		return
	}

	if !organisation.CodeAgenceValide(req.AgenceCode) {
		reponse.Invalide(c, "Sélectionnez votre agence MoneyLand", "AGENCE_INVALIDE")
		return
	}

	tel := normaliserTelephone(req.Telephone)
	if len(tel) < 9 {
		reponse.Invalide(c, "Le numéro de téléphone est invalide", "TELEPHONE_INVALIDE")
		return
	}

	var existant Utilisateur
	err := s.db.Where("telephone = ?", tel).First(&existant).Error
	if err == nil {
		reponse.Erreur(c, 409,
			"Un compte existe déjà avec ce numéro. Connectez-vous ou utilisez « PIN oublié ».",
			"TELEPHONE_DEJA_UTILISE")
		return
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		reponse.Interne(c, err, "inscriptionClient/lookup")
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.CodePin), coutBcrypt)
	if err != nil {
		reponse.Interne(c, err, "inscriptionClient/bcrypt")
		return
	}
	pin := string(hash)

	u := Utilisateur{
		Telephone:  tel,
		TypeActeur: ActeurClient,
		CodePin:    &pin,
		Prenom:     req.Prenom,
		Nom:        req.Nom,
		AgenceCode: req.AgenceCode,
		Actif:      true,
	}
	if e := strings.TrimSpace(req.Email); e != "" {
		u.Email = &e
	}

	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&u).Error; err != nil {
			return err
		}
		audit.Journaliser(tx, audit.Entree{
			UtilisateurID: u.ID,
			Action:        "inscription_client",
			SchemaCible:   "auth",
			TableCible:    "utilisateurs",
			EnregistrementID: &u.ID,
			Details:       map[string]any{"telephone": tel, "agence": req.AgenceCode},
			IP:            c.ClientIP(),
			AgenceCode:    req.AgenceCode,
		})
		return audit.AFileDattente(tx, req.AgenceCode, "auth", "utilisateurs",
			audit.OpInsert, u.ID, versPublic(u))
	})
	if err != nil {
		reponse.Interne(c, err, "inscriptionClient/create")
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
		reponse.Invalide(c, "Renseignez votre numéro de téléphone et votre code PIN", "CHAMPS_MANQUANTS")
		return
	}

	tel := normaliserTelephone(req.Telephone)

	var u Utilisateur
	err := s.db.Where("telephone = ? AND type_acteur = ?", tel, ActeurClient).First(&u).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		reponse.Erreur(c, 401, "Aucun compte trouvé pour ce numéro", "IDENTIFIANTS_INVALIDES")
		return
	}
	if err != nil {
		reponse.Interne(c, err, "connexionClient/lookup")
		return
	}

	if !u.Actif {
		reponse.Erreur(c, 403, "Votre compte a été suspendu. Rapprochez-vous de votre agence.", "COMPTE_DESACTIVE")
		return
	}

	if u.EstBloque() {
		minutes := int(time.Until(*u.BloqueJusqua).Minutes()) + 1
		reponse.Erreur(c, 429,
			"Trop de tentatives échouées. Réessayez dans "+pluriel(minutes, "minute")+".", "COMPTE_BLOQUE")
		return
	}

	if u.CodePin == nil || bcrypt.CompareHashAndPassword([]byte(*u.CodePin), []byte(req.CodePin)) != nil {
		s.enregistrerEchec(&u)
		reponse.Erreur(c, 401, messagePinIncorrect, "IDENTIFIANTS_INVALIDES")
		return
	}

	s.finaliserConnexion(c, u, organisation.RoleClient)
}

// finaliserConnexion émet le jeton, enregistre la session et journalise.
func (s *Serveur) finaliserConnexion(c *gin.Context, u Utilisateur, role organisation.Role) {
	token, expire, err := jwtauth.Generer(u.ID, role, u.AgenceCode)
	if err != nil {
		reponse.Interne(c, err, "finaliserConnexion/jwt")
		return
	}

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
			UtilisateurID: u.ID,
			TokenJWT:      token,
			Appareil:      c.GetHeader("User-Agent"),
			IP:            c.ClientIP(),
			ExpireLe:      expire,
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
		reponse.Interne(c, err, "finaliserConnexion/session")
		return
	}

	u.Role = &role
	reponse.OK(c, ReponseConnexion{
		Token:       token,
		Utilisateur: versPublic(u),
		ExpireLe:    expire.Format(time.RFC3339),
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
		reponse.Erreur(c, 401, "Authentification requise", "NON_AUTHENTIFIE")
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
		reponse.Interne(c, err, "deconnexion")
		return
	}

	reponse.OK(c, gin.H{"message": "Déconnexion réussie"})
}

// ─── Profil de l'utilisateur connecté ───────────────────────────────────────

func (s *Serveur) moi(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	var u Utilisateur
	if err := s.db.First(&u, "id = ?", claims.UtilisateurID).Error; err != nil {
		reponse.Introuvable(c, "Utilisateur introuvable")
		return
	}
	reponse.OK(c, versPublic(u))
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
		reponse.Invalide(c, "Tous les champs obligatoires doivent être renseignés", "CHAMPS_MANQUANTS")
		return
	}

	if !organisation.RoleValide(req.Role) || organisation.Role(req.Role) == organisation.RoleClient {
		reponse.Invalide(c, "Le rôle indiqué n'existe pas", "ROLE_INVALIDE")
		return
	}
	if !organisation.CodeAgenceValide(req.AgenceCode) {
		reponse.Invalide(c, "L'agence indiquée n'existe pas dans le réseau", "AGENCE_INVALIDE")
		return
	}

	// Un chef d'agence ne recrute que pour sa propre agence.
	if claims.Role != organisation.RoleDirectionGenerale && req.AgenceCode != claims.AgenceCode {
		reponse.Erreur(c, 403, "Vous ne pouvez créer du personnel que pour votre agence", "AGENCE_NON_AUTORISEE")
		return
	}

	tel := normaliserTelephone(req.Telephone)
	if len(tel) < 9 {
		reponse.Invalide(c, "Le numéro de téléphone est invalide", "TELEPHONE_INVALIDE")
		return
	}

	var existant int64
	s.db.Model(&Utilisateur{}).Where("telephone = ?", tel).Count(&existant)
	if existant > 0 {
		reponse.Invalide(c, "Ce numéro de téléphone est déjà enregistré", "TELEPHONE_EXISTANT")
		return
	}

	// Mot de passe temporaire communiqué par SMS ; à changer à la 1re connexion.
	motDePasseTemp := genererMotDePasseTemporaire()
	hash, err := bcrypt.GenerateFromPassword([]byte(motDePasseTemp), coutBcrypt)
	if err != nil {
		reponse.Interne(c, err, "creerPersonnel/bcrypt")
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
		reponse.Interne(c, err, "creerPersonnel/create")
		return
	}

	// TODO: envoyer le mot de passe temporaire par SMS via le service Notifications.
	reponse.Cree(c, gin.H{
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
		reponse.Interne(c, err, "listerPersonnel")
		return
	}

	sortie := make([]UtilisateurPublic, 0, len(utilisateurs))
	for _, u := range utilisateurs {
		sortie = append(sortie, versPublic(u))
	}
	reponse.OK(c, sortie)
}

type requeteStatutPersonnel struct {
	Actif *bool `json:"actif" binding:"required"`
}

func (s *Serveur) modifierStatutPersonnel(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		reponse.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteStatutPersonnel
	if err := c.ShouldBindJSON(&req); err != nil {
		reponse.Invalide(c, "Le statut est requis", "CHAMPS_MANQUANTS")
		return
	}

	if id == claims.UtilisateurID {
		reponse.Invalide(c, "Vous ne pouvez pas désactiver votre propre compte", "AUTO_DESACTIVATION")
		return
	}

	var u Utilisateur
	if err := s.db.First(&u, "id = ? AND type_acteur = ?", id, ActeurPersonnel).Error; err != nil {
		reponse.Introuvable(c, "Membre du personnel introuvable")
		return
	}

	if claims.Role != organisation.RoleDirectionGenerale && u.AgenceCode != claims.AgenceCode {
		reponse.Erreur(c, 403, "Ce membre n'appartient pas à votre agence", "AGENCE_NON_AUTORISEE")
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
		reponse.Interne(c, err, "modifierStatutPersonnel")
		return
	}

	u.Actif = *req.Actif
	reponse.OK(c, versPublic(u))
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
