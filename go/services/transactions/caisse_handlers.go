package main

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/moneyland/mymofi/shared/audit"
	"github.com/moneyland/mymofi/shared/jwtauth"
	"github.com/moneyland/mymofi/shared/organisation"
	"github.com/moneyland/mymofi/shared/response"
)

// ─── État de ma caisse ───────────────────────────────────────────────────────

// maCaisse renvoie la caisse de la caissière connectée et sa session en cours.
func (s *Serveur) maCaisse(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	var caisse Caisse
	err := s.db.Where("caissiere_id = ? AND active = true", claims.UtilisateurID).First(&caisse).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		response.Introuvable(c,
			"Aucune caisse ne vous est attribuée. Contactez votre chef d'agence.")
		return
	}
	if err != nil {
		response.Interne(c, err, "maCaisse/lookup")
		return
	}

	var session SessionCaisse
	err = s.db.Where("caisse_id = ? AND statut = ?", caisse.ID, SessionOuverte).
		First(&session).Error

	if errors.Is(err, gorm.ErrRecordNotFound) {
		response.OK(c, EtatCaisse{Caisse: caisse, Session: nil, DoitOuvrir: true})
		return
	}
	if err != nil {
		response.Interne(c, err, "maCaisse/session")
		return
	}

	response.OK(c, EtatCaisse{
		Caisse:         caisse,
		Session:        &session,
		SoldeTheorique: session.SoldeTheorique(),
		DoitOuvrir:     false,
	})
}

// ─── Ouverture ───────────────────────────────────────────────────────────────

type requeteOuvertureCaisse struct {
	FondDeCaisse int64 `json:"fondDeCaisse"`
}

func (s *Serveur) ouvrirCaisse(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	var req requeteOuvertureCaisse
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Déclarez le fond de caisse", "CHAMPS_MANQUANTS")
		return
	}
	if req.FondDeCaisse < 0 {
		response.Invalide(c, "Le fond de caisse ne peut pas être négatif", "MONTANT_INVALIDE")
		return
	}

	var session SessionCaisse
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var caisse Caisse
		if err := tx.Where("caissiere_id = ? AND active = true", claims.UtilisateurID).
			First(&caisse).Error; err != nil {
			return errMetier{404,
				"Aucune caisse ne vous est attribuée. Contactez votre chef d'agence.",
				"CAISSE_INTROUVABLE"}
		}

		// Une seule session ouverte à la fois : sans ce contrôle, deux
		// ouvertures créeraient deux sessions et le solde théorique deviendrait
		// ininterprétable.
		var ouvertes int64
		if err := tx.Model(&SessionCaisse{}).
			Where("caisse_id = ? AND statut = ?", caisse.ID, SessionOuverte).
			Count(&ouvertes).Error; err != nil {
			return err
		}
		if ouvertes > 0 {
			return errMetier{400,
				"Votre caisse est déjà ouverte. Arrêtez la session en cours avant d'en ouvrir une nouvelle.",
				"SESSION_DEJA_OUVERTE"}
		}

		session = SessionCaisse{
			CaisseID:     caisse.ID,
			CaissiereID:  claims.UtilisateurID,
			AgenceCode:   caisse.AgenceCode,
			FondDeCaisse: req.FondDeCaisse,
			Statut:       SessionOuverte,
			OuverteLe:    time.Now(),
		}
		if err := tx.Create(&session).Error; err != nil {
			return err
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           "ouverture_caisse",
			SchemaCible:      "transactions",
			TableCible:       "sessions_caisse",
			EnregistrementID: &session.ID,
			Details:          map[string]any{"fondDeCaisse": req.FondDeCaisse},
			IP:               c.ClientIP(),
			AgenceCode:       claims.AgenceCode,
		})

		return audit.AFileDattente(tx, claims.AgenceCode, "transactions", "sessions_caisse",
			audit.OpInsert, session.ID, session)
	})
	if err != nil {
		repondreErreur(c, err, "ouvrirCaisse")
		return
	}

	response.Cree(c, session)
}

// ─── Arrêté ──────────────────────────────────────────────────────────────────

type requeteArreteCaisse struct {
	MontantCompte int64  `json:"montantCompte"`
	Justification string `json:"justification"`
}

// arreterCaisse clôt la session après comptage physique.
//
// L'écart est calculé et conservé tel quel. Il n'est jamais absorbé : c'est
// précisément ce chiffre que le chef d'agence contrôle.
func (s *Serveur) arreterCaisse(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	var req requeteArreteCaisse
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Indiquez le montant compté en caisse", "CHAMPS_MANQUANTS")
		return
	}
	if req.MontantCompte < 0 {
		response.Invalide(c, "Le montant compté ne peut pas être négatif", "MONTANT_INVALIDE")
		return
	}

	var session SessionCaisse
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var caisse Caisse
		if err := tx.Where("caissiere_id = ? AND active = true", claims.UtilisateurID).
			First(&caisse).Error; err != nil {
			return errMetier{404, "Aucune caisse ne vous est attribuée.", "CAISSE_INTROUVABLE"}
		}

		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("caisse_id = ? AND statut = ?", caisse.ID, SessionOuverte).
			First(&session).Error; err != nil {
			return errMetier{400, "Aucune session de caisse n'est ouverte.", "AUCUNE_SESSION"}
		}

		// Un retrait en attente de validation DG n'a pas encore quitté la
		// caisse : arrêter maintenant fausserait le comptage.
		var enAttente int64
		if err := tx.Model(&Transaction{}).
			Where("statut = ? AND effectue_par = ? AND created_at >= ?",
				TxEnAttenteValidation, claims.UtilisateurID, session.OuverteLe).
			Count(&enAttente).Error; err != nil {
			return err
		}
		if enAttente > 0 {
			return errMetier{400,
				"Vous avez " + pluriel(int(enAttente), "retrait") +
					" en attente de validation par la Direction Générale. " +
					"Attendez la décision avant d'arrêter votre caisse.",
				"RETRAITS_EN_ATTENTE"}
		}

		ecart := session.EcartCalcule(req.MontantCompte)
		justification := strings.TrimSpace(req.Justification)

		// Un écart exige une explication écrite : c'est la trace qui permet au
		// chef d'agence de trancher entre erreur de comptage et manquant réel.
		if abs64(ecart) > EcartTolere && justification == "" {
			return errMetier{400,
				"Votre comptage présente un écart de " + formaterFcfa(abs64(ecart)) +
					" (" + libelleEcart(ecart) + "). Justifiez-le avant d'arrêter la caisse.",
				"JUSTIFICATION_REQUISE"}
		}

		maintenant := time.Now()
		maj := map[string]any{
			"montant_compte": req.MontantCompte,
			"ecart":          ecart,
			"statut":         SessionArretee,
			"arretee_le":     maintenant,
		}
		if justification != "" {
			maj["justification"] = justification
		}

		if err := tx.Model(&SessionCaisse{}).Where("id = ?", session.ID).
			Updates(maj).Error; err != nil {
			return err
		}

		session.MontantCompte = &req.MontantCompte
		session.Ecart = &ecart
		session.Statut = SessionArretee
		session.ArreteeLe = &maintenant
		if justification != "" {
			session.Justification = &justification
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           "arrete_caisse",
			SchemaCible:      "transactions",
			TableCible:       "sessions_caisse",
			EnregistrementID: &session.ID,
			Details: map[string]any{
				"soldeTheorique": session.SoldeTheorique(),
				"montantCompte":  req.MontantCompte,
				"ecart":          ecart,
				"justification":  justification,
			},
			IP:         c.ClientIP(),
			AgenceCode: claims.AgenceCode,
		})

		return audit.AFileDattente(tx, claims.AgenceCode, "transactions", "sessions_caisse",
			audit.OpUpdate, session.ID, maj)
	})
	if err != nil {
		repondreErreur(c, err, "arreterCaisse")
		return
	}

	response.OK(c, session)
}

// ─── Contrôle par le chef d'agence ───────────────────────────────────────────

// sessionsAControler liste les arrêtés en attente de validation.
func (s *Serveur) sessionsAControler(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	q := s.db.Where("statut = ?", SessionArretee)
	if claims.Role != organisation.RoleDirectionGenerale {
		q = q.Where("agence_code = ?", claims.AgenceCode)
	}

	var sessions []SessionCaisse
	if err := q.Order("arretee_le DESC").Limit(100).Find(&sessions).Error; err != nil {
		response.Interne(c, err, "sessionsAControler")
		return
	}

	response.OK(c, s.enrichirSessions(sessions))
}

// historiqueCaisses donne les sessions passées.
func (s *Serveur) historiqueCaisses(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	q := s.db.Model(&SessionCaisse{})
	if claims.Role != organisation.RoleDirectionGenerale {
		q = q.Where("agence_code = ?", claims.AgenceCode)
	}
	if caissiere := c.Query("caissiereId"); caissiere != "" {
		id, err := uuid.Parse(caissiere)
		if err != nil {
			response.Invalide(c, "Identifiant de caissière invalide", "ID_INVALIDE")
			return
		}
		q = q.Where("caissiere_id = ?", id)
	}
	// Filtre sur les écarts : c'est ce qu'un contrôleur vient chercher.
	if c.Query("avecEcart") == "1" {
		q = q.Where("ecart IS NOT NULL AND ecart <> 0")
	}

	limite := 100
	if v := c.Query("limite"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
			limite = n
		}
	}

	var sessions []SessionCaisse
	if err := q.Order("ouverte_le DESC").Limit(limite).Find(&sessions).Error; err != nil {
		response.Interne(c, err, "historiqueCaisses")
		return
	}

	response.OK(c, s.enrichirSessions(sessions))
}

type requeteValidationSession struct {
	Observation string `json:"observation"`
}

// validerSession clôt le contrôle du chef d'agence.
func (s *Serveur) validerSession(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteValidationSession
	_ = c.ShouldBindJSON(&req)
	observation := strings.TrimSpace(req.Observation)

	var session SessionCaisse
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&session, "id = ?", id).Error; err != nil {
			return errMetier{404, "Session introuvable", "SESSION_INTROUVABLE"}
		}

		if claims.Role != organisation.RoleDirectionGenerale &&
			session.AgenceCode != claims.AgenceCode {
			return errMetier{403, "Cette caisse appartient à une autre agence", "AGENCE_NON_AUTORISEE"}
		}
		if session.Statut != SessionArretee {
			return errMetier{400, "Seule une session arrêtée peut être validée.", "STATUT_INVALIDE"}
		}

		// Un écart engage le chef d'agence : il consigne son constat plutôt que
		// de se contenter d'un clic.
		if session.Ecart != nil && abs64(*session.Ecart) > EcartTolere && observation == "" {
			return errMetier{400,
				"Cette session présente un écart de " + formaterFcfa(abs64(*session.Ecart)) +
					". Consignez votre constat avant de valider.",
				"OBSERVATION_REQUISE"}
		}

		maintenant := time.Now()
		maj := map[string]any{
			"statut":      SessionValidee,
			"validee_par": claims.UtilisateurID,
			"validee_le":  maintenant,
		}
		if observation != "" {
			maj["observation"] = observation
		}

		if err := tx.Model(&SessionCaisse{}).Where("id = ?", id).Updates(maj).Error; err != nil {
			return err
		}

		session.Statut = SessionValidee
		session.ValideePar = &claims.UtilisateurID
		session.ValideeLe = &maintenant
		if observation != "" {
			session.Observation = &observation
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           "validation_caisse",
			SchemaCible:      "transactions",
			TableCible:       "sessions_caisse",
			EnregistrementID: &id,
			Details: map[string]any{
				"caissiereId": session.CaissiereID,
				"ecart":       session.Ecart,
				"observation": observation,
			},
			IP:         c.ClientIP(),
			AgenceCode: claims.AgenceCode,
		})

		return audit.AFileDattente(tx, claims.AgenceCode, "transactions", "sessions_caisse",
			audit.OpUpdate, id, maj)
	})
	if err != nil {
		repondreErreur(c, err, "validerSession")
		return
	}

	response.OK(c, session)
}

// ─── Administration des caisses ──────────────────────────────────────────────

type requeteCreationCaisse struct {
	Libelle     string `json:"libelle" binding:"required,min=2,max=100"`
	CaissiereID string `json:"caissiereId" binding:"required"`
}

// creerCaisse attribue une caisse à une caissière.
func (s *Serveur) creerCaisse(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	var req requeteCreationCaisse
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Le libellé et la caissière sont obligatoires", "CHAMPS_MANQUANTS")
		return
	}

	caissiereID, err := uuid.Parse(req.CaissiereID)
	if err != nil {
		response.Invalide(c, "Identifiant de caissière invalide", "ID_INVALIDE")
		return
	}

	var caisse Caisse
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var titulaire UtilisateurLecture
		if err := tx.First(&titulaire, "id = ?", caissiereID).Error; err != nil {
			return errMetier{404, "Cette personne n'existe pas", "UTILISATEUR_INTROUVABLE"}
		}
		if titulaire.Role == nil || *titulaire.Role != string(organisation.RoleCaissiere) {
			return errMetier{400,
				"Une caisse ne peut être attribuée qu'à une caissière.", "ROLE_INVALIDE"}
		}

		var existante int64
		if err := tx.Model(&Caisse{}).
			Where("caissiere_id = ? AND active = true", caissiereID).
			Count(&existante).Error; err != nil {
			return err
		}
		if existante > 0 {
			return errMetier{400,
				"Cette caissière dispose déjà d'une caisse active.", "CAISSE_EXISTANTE"}
		}

		caisse = Caisse{
			Libelle:     req.Libelle,
			CaissiereID: caissiereID,
			AgenceCode:  claims.AgenceCode,
			Active:      true,
		}
		return tx.Create(&caisse).Error
	})
	if err != nil {
		repondreErreur(c, err, "creerCaisse")
		return
	}

	response.Cree(c, caisse)
}

// listerCaisses donne les caisses de l'agence.
func (s *Serveur) listerCaisses(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	q := s.db.Model(&Caisse{})
	if claims.Role != organisation.RoleDirectionGenerale {
		q = q.Where("agence_code = ?", claims.AgenceCode)
	}

	var caisses []Caisse
	if err := q.Order("libelle").Find(&caisses).Error; err != nil {
		response.Interne(c, err, "listerCaisses")
		return
	}
	response.OK(c, caisses)
}

// ─── Utilitaires ─────────────────────────────────────────────────────────────

// enrichirSessions ajoute le nom de la caissière et le libellé de la caisse.
//
// Deux requêtes au total, quel que soit le nombre de sessions.
func (s *Serveur) enrichirSessions(sessions []SessionCaisse) []LigneControle {
	if len(sessions) == 0 {
		return []LigneControle{}
	}

	caissiereIDs := make([]uuid.UUID, 0, len(sessions))
	caisseIDs := make([]uuid.UUID, 0, len(sessions))
	for _, session := range sessions {
		caissiereIDs = append(caissiereIDs, session.CaissiereID)
		caisseIDs = append(caisseIDs, session.CaisseID)
	}

	var titulaires []UtilisateurLecture
	s.db.Where("id IN ?", caissiereIDs).Find(&titulaires)
	nomParID := make(map[uuid.UUID]string, len(titulaires))
	for _, t := range titulaires {
		nomParID[t.ID] = strings.TrimSpace(t.Prenom + " " + t.Nom)
	}

	var caisses []Caisse
	s.db.Where("id IN ?", caisseIDs).Find(&caisses)
	libelleParID := make(map[uuid.UUID]string, len(caisses))
	for _, caisse := range caisses {
		libelleParID[caisse.ID] = caisse.Libelle
	}

	lignes := make([]LigneControle, 0, len(sessions))
	for _, session := range sessions {
		lignes = append(lignes, LigneControle{
			Session:        session,
			CaissiereNom:   nomParID[session.CaissiereID],
			CaisseLibelle:  libelleParID[session.CaisseID],
			SoldeTheorique: session.SoldeTheorique(),
		})
	}
	return lignes
}

// sessionOuverteDe renvoie la session en cours d'une caissière, s'il y en a une.
//
// Appelée avant chaque encaissement : une opération sans session ouverte
// n'appartiendrait à aucun arrêté et échapperait au contrôle.
func sessionOuverteDe(tx *gorm.DB, caissiereID uuid.UUID) (*SessionCaisse, error) {
	var session SessionCaisse
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("caissiere_id = ? AND statut = ?", caissiereID, SessionOuverte).
		First(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &session, nil
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func libelleEcart(ecart int64) string {
	if ecart > 0 {
		return "excédent"
	}
	return "manquant"
}

func pluriel(n int, mot string) string {
	if n > 1 {
		return strconv.Itoa(n) + " " + mot + "s"
	}
	return strconv.Itoa(n) + " " + mot
}

// ─── Rattachement des opérations à la caisse ─────────────────────────────────

// sessionCaisseRequise renvoie la session ouverte de l'agent, en exigeant
// qu'elle existe lorsqu'il s'agit d'une caissière.
//
// Un chef d'agence ou la Direction Générale peuvent intervenir au guichet sans
// tenir de caisse : leurs opérations ne sont rattachées à aucune session.
func sessionCaisseRequise(tx *gorm.DB, claims *jwtauth.Claims) (*SessionCaisse, error) {
	if claims.Role != organisation.RoleCaissiere {
		return nil, nil
	}

	session, err := sessionOuverteDe(tx, claims.UtilisateurID)
	if err != nil {
		return nil, err
	}
	if session == nil {
		return nil, errMetier{400,
			"Votre caisse n'est pas ouverte. Déclarez votre fond de caisse avant d'encaisser.",
			"CAISSE_FERMEE"}
	}
	return session, nil
}

// crediterCaisse enregistre une entrée d'espèces dans la session.
func crediterCaisse(tx *gorm.DB, session *SessionCaisse, montant int64) error {
	if session == nil {
		return nil
	}
	return tx.Model(&SessionCaisse{}).Where("id = ?", session.ID).Updates(map[string]any{
		"total_encaisse": gorm.Expr("total_encaisse + ?", montant),
		"nombre_depots":  gorm.Expr("nombre_depots + 1"),
	}).Error
}

// debiterCaisse enregistre une sortie d'espèces de la session.
func debiterCaisse(tx *gorm.DB, session *SessionCaisse, montant int64) error {
	if session == nil {
		return nil
	}
	return tx.Model(&SessionCaisse{}).Where("id = ?", session.ID).Updates(map[string]any{
		"total_decaisse":  gorm.Expr("total_decaisse + ?", montant),
		"nombre_retraits": gorm.Expr("nombre_retraits + 1"),
	}).Error
}
