package main

import (
	"errors"
	"net/http"
	"os"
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

type Serveur struct {
	db *gorm.DB
}

func (s *Serveur) seuilComiteGeneral() int64 {
	var cfg ConfigLecture
	if err := s.db.First(&cfg, "cle = ?", "seuil_credit_comite_general").Error; err != nil {
		return organisation.SeuilCreditComiteGeneralDefaut
	}
	v, err := strconv.ParseInt(strings.TrimSpace(cfg.Valeur), 10, 64)
	if err != nil {
		return organisation.SeuilCreditComiteGeneralDefaut
	}
	return v
}

// ─── Soumission d'une demande ───────────────────────────────────────────────

type requeteDemande struct {
	ClientID       string `json:"clientId" binding:"required"`
	TypeCredit     string `json:"typeCredit" binding:"required"`
	MontantDemande int64  `json:"montantDemande" binding:"required,gt=0"`
	DureeMois      int    `json:"dureeMois" binding:"required,gt=0,lte=120"`
	Objet          string `json:"objet"`
}

func (s *Serveur) soumettreDemande(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	var req requeteDemande
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Client, type de crédit, montant et durée sont obligatoires", "CHAMPS_MANQUANTS")
		return
	}

	clientID, err := uuid.Parse(req.ClientID)
	if err != nil {
		response.Invalide(c, "Identifiant client invalide", "ID_INVALIDE")
		return
	}
	if claims.Role == organisation.RoleClient && claims.UtilisateurID != clientID {
		response.Erreur(c, 403, "Vous ne pouvez déposer une demande que pour vous-même", "NON_AUTORISE")
		return
	}

	if !organisation.TypeCreditValide(req.TypeCredit) {
		response.Invalide(c, "Le type de crédit demandé n'existe pas", "TYPE_CREDIT_INVALIDE")
		return
	}
	typeCredit := organisation.TypeCredit(req.TypeCredit)

	plafond := organisation.PlafondCredit[typeCredit]
	if req.MontantDemande > plafond {
		response.Invalide(c,
			"Le plafond pour un crédit "+string(typeCredit)+" est de "+formaterFcfa(plafond),
			"PLAFOND_DEPASSE")
		return
	}

	// Un client ne peut pas cumuler deux demandes en cours pour le même produit.
	var enCours int64
	s.db.Model(&DemandeCredit{}).
		Where("client_id = ? AND type_credit = ? AND statut IN ?",
			clientID, typeCredit,
			[]StatutDemande{DemandeSoumise, DemandeEnAnalyse, DemandeEnComiteAgence, DemandeEnComiteGeneral}).
		Count(&enCours)
	if enCours > 0 {
		response.Invalide(c,
			"Ce client a déjà une demande de ce type en cours d'examen", "DEMANDE_EN_COURS")
		return
	}

	comite := organisation.ComiteCompetent(req.MontantDemande, s.seuilComiteGeneral())

	var demande DemandeCredit
	err = s.db.Transaction(func(tx *gorm.DB) error {
		var total int64
		if err := tx.Model(&DemandeCredit{}).
			Where("reference LIKE ?", "CRD-"+claims.AgenceCode+"-"+time.Now().Format("20060102")+"-%").
			Count(&total).Error; err != nil {
			return err
		}

		demande = DemandeCredit{
			Reference:       prochaineReference(total, claims.AgenceCode),
			ClientID:        clientID,
			TypeCredit:      typeCredit,
			MontantDemande:  req.MontantDemande,
			DureeMois:       req.DureeMois,
			Objet:           optionnel(req.Objet),
			ComiteCompetent: comite,
			Statut:          statutInitial(comite),
			AgenceCode:      claims.AgenceCode,
			SoumisPar:       claims.UtilisateurID,
		}
		if err := tx.Create(&demande).Error; err != nil {
			return err
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           audit.ActionDemandeCredit,
			SchemaCible:      "credits",
			TableCible:       "demandes_credit",
			EnregistrementID: &demande.ID,
			Details: map[string]any{
				"reference": demande.Reference,
				"montant":   req.MontantDemande,
				"comite":    comite,
			},
			IP:         c.ClientIP(),
			AgenceCode: claims.AgenceCode,
		})

		return audit.AFileDattente(tx, claims.AgenceCode, "credits", "demandes_credit",
			audit.OpInsert, demande.ID, demande)
	})
	if err != nil {
		response.Interne(c, err, "soumettreDemande")
		return
	}

	// Le comité compétent est prévenu dès la saisie. Au-delà du seuil, c'est
	// le siège qui tranche : il doit voir le dossier arriver, pas le
	// découvrir en consultant une liste.
	lien := "/credits/comite"
	if comite == organisation.ComiteGeneral {
		notifierComiteGeneral("Crédit à examiner en comité général",
			nomAgence(claims.AgenceCode)+" a déposé une demande de "+
				formaterFcfa(req.MontantDemande)+" ("+string(typeCredit)+
				"), au-delà du seuil du comité d'agence.", lien)
	} else {
		notifierComiteAgence(claims.AgenceCode, "Nouvelle demande de crédit",
			"Demande de "+formaterFcfa(req.MontantDemande)+" ("+string(typeCredit)+
				") à examiner en comité d'agence.", lien)
	}

	response.Cree(c, demande)
}

// ─── Consultation des demandes ──────────────────────────────────────────────

func (s *Serveur) listerDemandes(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	q := s.db.Model(&DemandeCredit{})

	// Le comité général siège au siège : il voit tout le réseau. Les autres
	// rôles restent cantonnés à leur agence.
	if claims.Role != organisation.RoleDirectionGenerale &&
		claims.Role != organisation.RoleComiteCreditGeneral {
		q = q.Where("agence_code = ?", claims.AgenceCode)
	}
	if statut := c.Query("statut"); statut != "" {
		q = q.Where("statut = ?", statut)
	}
	if clientID := c.Query("clientId"); clientID != "" {
		id, err := uuid.Parse(clientID)
		if err != nil {
			response.Invalide(c, "Identifiant client invalide", "ID_INVALIDE")
			return
		}
		q = q.Where("client_id = ?", id)
	}

	var demandes []DemandeCredit
	if err := q.Order("created_at DESC").Limit(200).Find(&demandes).Error; err != nil {
		response.Interne(c, err, "listerDemandes")
		return
	}
	response.OK(c, demandes)
}

func (s *Serveur) detailDemande(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var demande DemandeCredit
	if err := s.db.First(&demande, "id = ?", id).Error; err != nil {
		response.Introuvable(c, "Demande introuvable")
		return
	}

	var votes []VoteComite
	s.db.Where("demande_id = ?", id).Order("created_at").Find(&votes)

	response.OK(c, DetailDemande{Demande: demande, Votes: votes})
}

// ─── Vote du comité ─────────────────────────────────────────────────────────

type requeteVote struct {
	Vote        string `json:"vote" binding:"required,oneof=pour contre abstention"`
	Commentaire string `json:"commentaire"`
	Comite      string `json:"comite"`
}

func (s *Serveur) voter(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	demandeID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteVote
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Le vote doit être « pour », « contre » ou « abstention »", "VOTE_INVALIDE")
		return
	}
	if req.Vote == string(VoteContre) && strings.TrimSpace(req.Commentaire) == "" {
		response.Invalide(c, "Un commentaire est obligatoire pour voter contre", "COMMENTAIRE_REQUIS")
		return
	}

	var demande DemandeCredit
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&demande, "id = ?", demandeID).Error; err != nil {
			return errMetier{404, "Demande introuvable", "DEMANDE_INTROUVABLE"}
		}

		if demande.Statut != DemandeEnComiteAgence && demande.Statut != DemandeEnComiteGeneral {
			return errMetier{400, "Cette demande n'est plus soumise au vote", "VOTE_CLOS"}
		}

		// Le comité d'agence ne statue pas sur un dossier qui relève du général.
		if demande.ComiteCompetent == organisation.ComiteGeneral &&
			claims.Role != organisation.RoleComiteCreditGeneral &&
			claims.Role != organisation.RoleDirectionGenerale {
			return errMetier{403,
				"Cette demande relève du comité de crédit général", "COMITE_NON_COMPETENT"}
		}
		if demande.ComiteCompetent == organisation.ComiteAgence &&
			claims.AgenceCode != demande.AgenceCode &&
			claims.Role != organisation.RoleDirectionGenerale {
			return errMetier{403, "Cette demande relève d'une autre agence", "AGENCE_NON_AUTORISEE"}
		}

		// Un membre ne vote qu'une fois.
		var dejaVote int64
		tx.Model(&VoteComite{}).
			Where("demande_id = ? AND membre_id = ?", demandeID, claims.UtilisateurID).
			Count(&dejaVote)
		if dejaVote > 0 {
			return errMetier{400, "Vous avez déjà voté sur cette demande", "DEJA_VOTE"}
		}

		var membre UtilisateurLecture
		tx.First(&membre, "id = ?", claims.UtilisateurID)

		vote := VoteComite{
			DemandeID:   demandeID,
			MembreID:    claims.UtilisateurID,
			MembreNom:   strings.TrimSpace(membre.Prenom + " " + membre.Nom),
			Vote:        Decision(req.Vote),
			Commentaire: optionnel(req.Commentaire),
		}
		if err := tx.Create(&vote).Error; err != nil {
			return err
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           audit.ActionVoteComite,
			SchemaCible:      "credits",
			TableCible:       "votes_comite",
			EnregistrementID: &demandeID,
			Details:          map[string]any{"vote": req.Vote, "reference": demande.Reference},
			IP:               c.ClientIP(),
			AgenceCode:       claims.AgenceCode,
		})

		// Dépouillement : la décision tombe dès que le quorum est atteint.
		var votes []VoteComite
		if err := tx.Where("demande_id = ?", demandeID).Find(&votes).Error; err != nil {
			return err
		}

		accordee, statue := depouiller(votes).Tranchee()
		if !statue {
			return nil
		}

		if !accordee {
			motif := "Refusé par le comité"
			if err := tx.Model(&DemandeCredit{}).Where("id = ?", demandeID).Updates(map[string]any{
				"statut":      DemandeRefusee,
				"motif_refus": motif,
			}).Error; err != nil {
				return err
			}
			demande.Statut = DemandeRefusee
			demande.MotifRefus = &motif
			return nil
		}

		// Accordé : on ouvre le crédit et on génère l'échéancier.
		var compte CompteLecture
		if err := tx.Where("client_id = ? AND statut = ?", demande.ClientID, "actif").
			First(&compte).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errMetier{400,
					"Le client n'a aucun compte actif pour recevoir les fonds", "COMPTE_ABSENT"}
			}
			return err
		}

		credit, echeances := creditDepuisDemande(demande, compte.ID)
		if err := tx.Create(&credit).Error; err != nil {
			return err
		}
		for i := range echeances {
			echeances[i].CreditID = credit.ID
		}
		if err := tx.Create(&echeances).Error; err != nil {
			return err
		}

		if err := tx.Model(&DemandeCredit{}).Where("id = ?", demandeID).
			Update("statut", DemandeAccordee).Error; err != nil {
			return err
		}
		demande.Statut = DemandeAccordee

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           audit.ActionValidationCredit,
			SchemaCible:      "credits",
			TableCible:       "credits",
			EnregistrementID: &credit.ID,
			Details: map[string]any{
				"reference":        demande.Reference,
				"montant":          credit.Montant,
				"taux":             credit.TauxInteret,
				"totalARembourser": credit.TotalARembourser,
			},
			IP:         c.ClientIP(),
			AgenceCode: demande.AgenceCode,
		})

		return audit.AFileDattente(tx, demande.AgenceCode, "credits", "credits",
			audit.OpInsert, credit.ID, credit)
	})
	if err != nil {
		repondreErreur(c, err, "voter")
		return
	}

	response.OK(c, demande)
}

// ─── Crédits en cours ───────────────────────────────────────────────────────

func (s *Serveur) listerCredits(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	q := s.db.Model(&Credit{})
	if claims.Role != organisation.RoleDirectionGenerale &&
		claims.Role != organisation.RoleComiteCreditGeneral {
		q = q.Where("agence_code = ?", claims.AgenceCode)
	}
	if clientID := c.Query("clientId"); clientID != "" {
		id, err := uuid.Parse(clientID)
		if err != nil {
			response.Invalide(c, "Identifiant client invalide", "ID_INVALIDE")
			return
		}
		q = q.Where("client_id = ?", id)
	}

	var credits []Credit
	if err := q.Order("created_at DESC").Limit(200).Find(&credits).Error; err != nil {
		response.Interne(c, err, "listerCredits")
		return
	}
	response.OK(c, credits)
}

func (s *Serveur) echeancier(c *gin.Context) {
	creditID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var echeances []Echeance
	if err := s.db.Where("credit_id = ?", creditID).Order("numero").Find(&echeances).Error; err != nil {
		response.Interne(c, err, "echeancier")
		return
	}
	response.OK(c, echeances)
}

// ─── Remboursement ──────────────────────────────────────────────────────────

type requeteRemboursement struct {
	EcheanceID string `json:"echeanceId" binding:"required"`
	Montant    int64  `json:"montant" binding:"required,gt=0"`
}

func (s *Serveur) enregistrerRemboursement(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	creditID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	if claims.Role == organisation.RoleClient {
		var credit Credit
		if err := s.db.First(&credit, "id = ?", creditID).Error; err != nil {
			response.Introuvable(c, "Crédit introuvable")
			return
		}
		if credit.ClientID != claims.UtilisateurID {
			response.Erreur(c, 403, "Vous ne pouvez rembourser que votre propre crédit", "NON_AUTORISE")
			return
		}
	}

	var req requeteRemboursement
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "L'échéance et un montant supérieur à zéro sont requis", "CHAMPS_MANQUANTS")
		return
	}

	echeanceID, err := uuid.Parse(req.EcheanceID)
	if err != nil {
		response.Invalide(c, "Identifiant d'échéance invalide", "ID_INVALIDE")
		return
	}

	var echeance Echeance
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&echeance, "id = ? AND credit_id = ?", echeanceID, creditID).Error; err != nil {
			return errMetier{404, "Échéance introuvable", "ECHEANCE_INTROUVABLE"}
		}
		if echeance.Statut == EcheancePayee {
			return errMetier{400, "Cette échéance est déjà soldée", "DEJA_PAYEE"}
		}

		restantEcheance := echeance.MontantTotalDu - echeance.MontantPaye
		if req.Montant > restantEcheance {
			return errMetier{400,
				"Le montant dépasse ce qui reste dû sur cette échéance (" +
					formaterFcfa(restantEcheance) + ")",
				"MONTANT_EXCESSIF"}
		}

		nouveauPaye := echeance.MontantPaye + req.Montant
		maj := map[string]any{"montant_paye": nouveauPaye}

		if nouveauPaye >= echeance.MontantTotalDu {
			aujourdhui := time.Now().Format("2006-01-02")
			maj["statut"] = EcheancePayee
			maj["date_paiement"] = aujourdhui
			echeance.Statut = EcheancePayee
			echeance.DatePaiement = &aujourdhui
		} else {
			maj["statut"] = EcheancePartiellementPayee
			echeance.Statut = EcheancePartiellementPayee
		}
		echeance.MontantPaye = nouveauPaye

		if err := tx.Model(&Echeance{}).Where("id = ?", echeanceID).Updates(maj).Error; err != nil {
			return err
		}

		// Report sur le crédit.
		var credit Credit
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&credit, "id = ?", creditID).Error; err != nil {
			return err
		}

		totalRembourse := credit.MontantRembourse + req.Montant
		majCredit := map[string]any{"montant_rembourse": totalRembourse}
		if totalRembourse >= credit.TotalARembourser {
			majCredit["statut"] = CreditSolde
		}
		if err := tx.Model(&Credit{}).Where("id = ?", creditID).Updates(majCredit).Error; err != nil {
			return err
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           "remboursement_credit",
			SchemaCible:      "credits",
			TableCible:       "echeances",
			EnregistrementID: &echeanceID,
			Details:          map[string]any{"montant": req.Montant, "echeance": echeance.Numero},
			IP:               c.ClientIP(),
			AgenceCode:       claims.AgenceCode,
		})

		return audit.AFileDattente(tx, claims.AgenceCode, "credits", "echeances",
			audit.OpUpdate, echeanceID, maj)
	})
	if err != nil {
		repondreErreur(c, err, "enregistrerRemboursement")
		return
	}

	response.OK(c, echeance)
}

// ─── Simulation (avant soumission) ──────────────────────────────────────────

func (s *Serveur) simuler(c *gin.Context) {
	typeCredit := c.Query("typeCredit")
	if !organisation.TypeCreditValide(typeCredit) {
		response.Invalide(c, "Le type de crédit demandé n'existe pas", "TYPE_CREDIT_INVALIDE")
		return
	}

	montant, err := strconv.ParseInt(c.Query("montant"), 10, 64)
	if err != nil || montant <= 0 {
		response.Invalide(c, "Le montant doit être un nombre supérieur à zéro", "MONTANT_INVALIDE")
		return
	}

	duree, err := strconv.Atoi(c.Query("dureeMois"))
	if err != nil || duree <= 0 || duree > 120 {
		response.Invalide(c, "La durée doit être comprise entre 1 et 120 mois", "DUREE_INVALIDE")
		return
	}

	t := organisation.TypeCredit(typeCredit)
	plafond := organisation.PlafondCredit[t]
	if montant > plafond {
		response.Invalide(c,
			"Le plafond pour un crédit "+typeCredit+" est de "+formaterFcfa(plafond),
			"PLAFOND_DEPASSE")
		return
	}

	taux := tauxPour(t)
	plan := CalculerPlan(montant, taux, duree, time.Now())

	response.OK(c, gin.H{
		"montant":          montant,
		"tauxInteret":      taux,
		"dureeMois":        duree,
		"mensualite":       plan.Mensualite,
		"totalARembourser": plan.TotalARembourser,
		"totalInterets":    plan.TotalInterets,
		"echeances":        plan.Echeances,
	})
}

// ─── Mise à jour du score IA (appel interne) ────────────────────────────────

type requeteScoreIa struct {
	ScoreIa          float64 `json:"scoreIa" binding:"required"`
	RecommandationIa string  `json:"recommandationIa"`
}

func (s *Serveur) majScoreIa(c *gin.Context) {
	// Route interne : elle écrit le score que le comité verra à l'écran. Sans
	// ce contrôle, n'importe qui sur le réseau de l'agence pourrait l'appeler
	// en visant le port du service, la Gateway ne protégeant que sa propre
	// façade.
	attendu := os.Getenv("INTERNE_SECRET")
	if attendu == "" {
		attendu = "mymofi-interne-dev"
	}
	if c.GetHeader("X-Interne-Secret") != attendu {
		response.Erreur(c, http.StatusForbidden,
			"Cette route est réservée aux services internes.", "ACCES_REFUSE")
		return
	}

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteScoreIa
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Le score est requis", "CHAMPS_MANQUANTS")
		return
	}

	err = s.db.Model(&DemandeCredit{}).Where("id = ?", id).Updates(map[string]any{
		"score_ia":          req.ScoreIa,
		"recommandation_ia": optionnel(req.RecommandationIa),
	}).Error
	if err != nil {
		response.Interne(c, err, "majScoreIa")
		return
	}

	response.OK(c, gin.H{"message": "Score enregistré"})
}

// ─── Erreurs et utilitaires ─────────────────────────────────────────────────

type errMetier struct {
	statut  int
	message string
	code    string
}

func (e errMetier) Error() string { return e.message }

func repondreErreur(c *gin.Context, err error, contexte string) {
	var e errMetier
	if errors.As(err, &e) {
		response.Erreur(c, e.statut, e.message, e.code)
		return
	}
	response.Interne(c, err, contexte)
}

func optionnel(v string) *string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	return &v
}

func formaterFcfa(montant int64) string {
	negatif := montant < 0
	if negatif {
		montant = -montant
	}
	if montant == 0 {
		return "0 FCFA"
	}
	var s string
	for i := 0; montant > 0; i++ {
		if i > 0 && i%3 == 0 {
			s = " " + s
		}
		s = string(rune('0'+montant%10)) + s
		montant /= 10
	}
	if negatif {
		s = "-" + s
	}
	return s + " FCFA"
}
