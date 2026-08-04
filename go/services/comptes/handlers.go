package main

import (
	"errors"
	"log"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/moneyland/mymofi/shared/audit"
	"github.com/moneyland/mymofi/shared/jwtauth"
	"github.com/moneyland/mymofi/shared/notification"
	"github.com/moneyland/mymofi/shared/organisation"
	"github.com/moneyland/mymofi/shared/reponse"
)

type Serveur struct {
	db *gorm.DB
}

// ─── Ouverture de compte ────────────────────────────────────────────────────

type requeteOuverture struct {
	Prenom        string `json:"prenom" binding:"required,min=2,max=100"`
	Nom           string `json:"nom" binding:"required,min=2,max=100"`
	Telephone     string `json:"telephone" binding:"required"`
	Email         string `json:"email"`
	DateNaissance string `json:"dateNaissance" binding:"required"`
	LieuNaissance string `json:"lieuNaissance"`
	Nationalite   string `json:"nationalite"`
	Profession    string `json:"profession"`
	Adresse       string `json:"adresse"`

	TypeCompte       string `json:"typeCompte" binding:"required"`
	VersementInitial int64  `json:"versementInitial"`
}

func (s *Serveur) ouvrirCompte(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	var req requeteOuverture
	if err := c.ShouldBindJSON(&req); err != nil {
		reponse.Invalide(c, "Tous les champs obligatoires doivent être renseignés", "CHAMPS_MANQUANTS")
		return
	}

	if !organisation.ProduitValide(req.TypeCompte) {
		reponse.Invalide(c, "Le type de compte demandé n'existe pas", "PRODUIT_INVALIDE")
		return
	}
	produit := organisation.CodeProduit(req.TypeCompte)
	conditions := organisation.Conditions[produit]

	// Le versement doit couvrir les frais d'adhésion ET laisser le solde minimum.
	minimum := conditions.MontantTotal + conditions.MinimumEnCompte
	if req.VersementInitial < minimum {
		reponse.Invalide(c,
			"Versement insuffisant : il faut au minimum "+formaterFcfa(minimum)+
				" ("+formaterFcfa(conditions.MontantTotal)+" de frais d'adhésion et "+
				formaterFcfa(conditions.MinimumEnCompte)+" de solde minimum)",
			"VERSEMENT_INSUFFISANT")
		return
	}

	tel := normaliserTelephone(req.Telephone)
	if len(tel) < 9 {
		reponse.Invalide(c, "Le numéro de téléphone est invalide", "TELEPHONE_INVALIDE")
		return
	}

	if _, err := time.Parse("2006-01-02", req.DateNaissance); err != nil {
		reponse.Invalide(c, "La date de naissance doit être au format AAAA-MM-JJ", "DATE_INVALIDE")
		return
	}

	var client Client
	var compte CompteBancaire

	err := s.db.Transaction(func(tx *gorm.DB) error {
		// Un même numéro peut ouvrir plusieurs comptes : on réutilise la fiche
		// client si elle existe déjà dans cette agence.
		err := tx.Where("telephone = ?", tel).First(&client).Error
		nouveauClient := errors.Is(err, gorm.ErrRecordNotFound)
		if err != nil && !nouveauClient {
			return err
		}

		if nouveauClient {
			numeroMembre, err := prochainNumeroMembre(tx, claims.AgenceCode)
			if err != nil {
				return err
			}

			// Si le client soumet lui-même depuis le mobile, sa fiche est liée
			// à son compte de connexion. Sinon (saisie au guichet),
			// l'utilisateur Auth sera créé quand il installera l'application.
			utilisateurID := uuid.New()
			if claims.Role == organisation.RoleClient {
				utilisateurID = claims.UtilisateurID
			}

			client = Client{
				UtilisateurID:      utilisateurID,
				Prenom:             req.Prenom,
				Nom:                req.Nom,
				DateNaissance:      req.DateNaissance,
				Telephone:          tel,
				NumeroMembre:       numeroMembre,
				AgenceRattachement: claims.AgenceCode,
				LieuNaissance:      optionnel(req.LieuNaissance),
				Nationalite:        optionnel(req.Nationalite),
				Profession:         optionnel(req.Profession),
				Adresse:            optionnel(req.Adresse),
				Email:              optionnel(req.Email),
			}
			if err := tx.Create(&client).Error; err != nil {
				return err
			}
		}

		numeroCompte, err := prochainNumeroCompte(tx, claims.AgenceCode, produit)
		if err != nil {
			return err
		}

		// Le solde initial est le versement moins les frais d'adhésion.
		// Part sociale et fonds de solidarité sont ventilés par le service
		// Cotisations lors de la validation du compte.
		compte = CompteBancaire{
			ClientID:     client.ID,
			NumeroCompte: numeroCompte,
			Type:         produit,
			Solde:        req.VersementInitial - conditions.MontantTotal,
			Statut:       CompteEnAttente,
			AgenceCode:   claims.AgenceCode,
		}
		if err := tx.Create(&compte).Error; err != nil {
			return err
		}

		// Les pièces attendues sont pré-inscrites, non validées : le chef
		// d'agence voit immédiatement ce qui manque.
		for _, typeDoc := range documentsRequis(produit) {
			doc := DocumentKyc{
				ClientID:      client.ID,
				CompteID:      &compte.ID,
				TypeDocument:  typeDoc,
				CheminFichier: "",
				Valide:        false,
			}
			if err := tx.Create(&doc).Error; err != nil {
				return err
			}
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           audit.ActionCreationCompte,
			SchemaCible:      "comptes",
			TableCible:       "comptes_bancaires",
			EnregistrementID: &compte.ID,
			Details: map[string]any{
				"numeroCompte": numeroCompte,
				"produit":      produit,
				"versement":    req.VersementInitial,
			},
			IP:         c.ClientIP(),
			AgenceCode: claims.AgenceCode,
		})

		return audit.AFileDattente(tx, claims.AgenceCode, "comptes", "comptes_bancaires",
			audit.OpInsert, compte.ID, compte)
	})
	if err != nil {
		reponse.Interne(c, err, "ouvrirCompte")
		return
	}

	// Le client sait immédiatement que son dossier est entré dans le circuit.
	notification.Envoyer(notification.Notification{
		UtilisateurID: client.UtilisateurID,
		Titre:         "Demande d'ouverture reçue",
		Message: "Votre demande d'ouverture de compte " + conditions.Libelle +
			" a bien été enregistrée. Elle sera examinée au guichet de votre agence.",
		Type:    notification.TypeCompte,
		CibleID: &compte.ID,
	})

	reponse.Cree(c, gin.H{"client": client, "compte": compte})
}

// ─── Transmission au chef d'agence (guichetière) ────────────────────────────

// transmettreDossier fait passer un dossier du guichet au bureau du chef
// d'agence. La guichetière atteste ici que les pièces physiques ont été vues
// et validées une à une — c'est le prérequis de la transmission.
func (s *Serveur) transmettreDossier(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		reponse.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var compte CompteBancaire
	if err := s.db.First(&compte, "id = ?", id).Error; err != nil {
		reponse.Introuvable(c, "Dossier introuvable")
		return
	}
	if compte.AgenceCode != claims.AgenceCode && claims.Role != organisation.RoleDirectionGenerale {
		reponse.Erreur(c, 403, "Ce dossier appartient à une autre agence", "AGENCE_NON_AUTORISEE")
		return
	}
	if compte.Statut != CompteEnAttente {
		reponse.Invalide(c, "Ce dossier n'est plus au guichet", "DEJA_TRANSMIS")
		return
	}

	// Aucune transmission avec des pièces manquantes ou non validées : le chef
	// d'agence ne doit recevoir que des dossiers complets.
	var incomplets int64
	s.db.Model(&DocumentKyc{}).
		Where("compte_id = ? AND (valide = false OR chemin_fichier = '')", id).
		Count(&incomplets)
	if incomplets > 0 {
		reponse.Invalide(c,
			"Toutes les pièces doivent être déposées et vérifiées avant de transmettre le dossier au chef d'agence",
			"DOCUMENTS_INCOMPLETS")
		return
	}

	maintenant := time.Now()
	err = s.db.Transaction(func(tx *gorm.DB) error {
		maj := map[string]any{
			"statut":      CompteTransmisChef,
			"verifie_par": claims.UtilisateurID,
			"verifie_le":  maintenant,
		}
		if err := tx.Model(&CompteBancaire{}).Where("id = ?", id).Updates(maj).Error; err != nil {
			return err
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           "transmission_dossier",
			SchemaCible:      "comptes",
			TableCible:       "comptes_bancaires",
			EnregistrementID: &id,
			IP:               c.ClientIP(),
			AgenceCode:       claims.AgenceCode,
		})

		return audit.AFileDattente(tx, claims.AgenceCode, "comptes", "comptes_bancaires",
			audit.OpUpdate, id, maj)
	})
	if err != nil {
		reponse.Interne(c, err, "transmettreDossier")
		return
	}

	var client Client
	if err := s.db.First(&client, "id = ?", compte.ClientID).Error; err == nil {
		notification.Envoyer(notification.Notification{
			UtilisateurID: client.UtilisateurID,
			Titre:         "Dossier vérifié",
			Message: "Vos pièces justificatives ont été vérifiées au guichet. " +
				"Votre dossier est maintenant chez le chef d'agence pour validation finale.",
			Type:    notification.TypeCompte,
			CibleID: &compte.ID,
		})
	}

	compte.Statut = CompteTransmisChef
	compte.VerifiePar = &claims.UtilisateurID
	compte.VerifieLe = &maintenant
	reponse.OK(c, compte)
}

// ─── Validation des dossiers ────────────────────────────────────────────────

// dossiersEnAttente sert les deux files du circuit :
//
//	?etape=guichet    → dossiers soumis, à vérifier par la guichetière
//	?etape=validation → dossiers transmis, à trancher par le chef d'agence
//
// Sans paramètre, l'étape découle du rôle de l'appelant.
func (s *Serveur) dossiersEnAttente(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	statutCherche := CompteTransmisChef
	etape := c.Query("etape")
	if etape == "guichet" || (etape == "" && claims.Role == organisation.RoleGuichetiere) {
		statutCherche = CompteEnAttente
	}

	q := s.db.Where("statut = ?", statutCherche)
	if claims.Role != organisation.RoleDirectionGenerale {
		q = q.Where("agence_code = ?", claims.AgenceCode)
	}

	var comptes []CompteBancaire
	if err := q.Order("created_at").Limit(200).Find(&comptes).Error; err != nil {
		reponse.Interne(c, err, "dossiersEnAttente/comptes")
		return
	}

	if len(comptes) == 0 {
		reponse.OK(c, []DossierAValider{})
		return
	}

	// Trois requêtes au total, quel que soit le nombre de dossiers. La boucle
	// précédente en faisait deux par dossier : à 200 dossiers en attente, cela
	// représentait 400 allers-retours vers PostgreSQL.
	clientIDs := make([]uuid.UUID, 0, len(comptes))
	compteIDs := make([]uuid.UUID, 0, len(comptes))
	for _, compte := range comptes {
		clientIDs = append(clientIDs, compte.ClientID)
		compteIDs = append(compteIDs, compte.ID)
	}

	var clients []Client
	if err := s.db.Where("id IN ?", clientIDs).Find(&clients).Error; err != nil {
		reponse.Interne(c, err, "dossiersEnAttente/clients")
		return
	}
	parClient := make(map[uuid.UUID]Client, len(clients))
	for _, cl := range clients {
		parClient[cl.ID] = cl
	}

	var documents []DocumentKyc
	if err := s.db.Where("compte_id IN ?", compteIDs).
		Order("type_document").Find(&documents).Error; err != nil {
		reponse.Interne(c, err, "dossiersEnAttente/documents")
		return
	}
	parCompte := make(map[uuid.UUID][]DocumentKyc, len(comptes))
	for _, doc := range documents {
		if doc.CompteID != nil {
			parCompte[*doc.CompteID] = append(parCompte[*doc.CompteID], doc)
		}
	}

	dossiers := make([]DossierAValider, 0, len(comptes))
	for _, compte := range comptes {
		client, connu := parClient[compte.ClientID]
		if !connu {
			// Compte orphelin : anomalie de données, on ne l'affiche pas au
			// chef d'agence mais on la trace pour investigation.
			log.Printf("warning: account %s references unknown client %s", compte.ID, compte.ClientID)
			continue
		}
		dossiers = append(dossiers, DossierAValider{
			Client:    client,
			Compte:    compte,
			Documents: parCompte[compte.ID],
		})
	}

	reponse.OK(c, dossiers)
}

type requeteValidation struct {
	Decision string `json:"decision" binding:"required,oneof=approuver rejeter"`
	Motif    string `json:"motif"`
}

func (s *Serveur) validerCompte(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		reponse.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteValidation
	if err := c.ShouldBindJSON(&req); err != nil {
		reponse.Invalide(c, "La décision doit être « approuver » ou « rejeter »", "DECISION_INVALIDE")
		return
	}
	if req.Decision == "rejeter" && strings.TrimSpace(req.Motif) == "" {
		reponse.Invalide(c, "Un motif est obligatoire pour rejeter un dossier", "MOTIF_REQUIS")
		return
	}

	var compte CompteBancaire
	if err := s.db.First(&compte, "id = ?", id).Error; err != nil {
		reponse.Introuvable(c, "Compte introuvable")
		return
	}

	if claims.Role != organisation.RoleDirectionGenerale && compte.AgenceCode != claims.AgenceCode {
		reponse.Erreur(c, 403, "Ce dossier appartient à une autre agence", "AGENCE_NON_AUTORISEE")
		return
	}

	// Le chef d'agence ne tranche que les dossiers passés par le guichet : un
	// dossier encore en_attente n'a pas été vérifié par la guichetière.
	if compte.Statut != CompteTransmisChef {
		if compte.Statut == CompteEnAttente {
			reponse.Invalide(c,
				"Ce dossier n'a pas encore été vérifié au guichet. La guichetière doit d'abord contrôler les pièces et transmettre le dossier.",
				"NON_TRANSMIS")
			return
		}
		reponse.Invalide(c, "Ce dossier a déjà été traité", "DEJA_TRAITE")
		return
	}

	// Un compte ne s'active que si toutes les pièces sont validées.
	if req.Decision == "approuver" {
		var manquants int64
		s.db.Model(&DocumentKyc{}).Where("compte_id = ? AND valide = false", id).Count(&manquants)
		if manquants > 0 {
			reponse.Invalide(c,
				"Toutes les pièces justificatives doivent être validées avant d'activer le compte",
				"DOCUMENTS_INCOMPLETS")
			return
		}
	}

	nouveauStatut := CompteActif
	if req.Decision == "rejeter" {
		nouveauStatut = CompteRefuse
	}

	maintenant := time.Now()
	err = s.db.Transaction(func(tx *gorm.DB) error {
		maj := map[string]any{
			"statut":     nouveauStatut,
			"valide_par": claims.UtilisateurID,
			"valide_le":  maintenant,
		}
		if req.Decision == "rejeter" {
			maj["motif_refus"] = req.Motif
		}
		if err := tx.Model(&CompteBancaire{}).Where("id = ?", id).Updates(maj).Error; err != nil {
			return err
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           audit.ActionValidationCompte,
			SchemaCible:      "comptes",
			TableCible:       "comptes_bancaires",
			EnregistrementID: &id,
			Details:          map[string]any{"decision": req.Decision, "motif": req.Motif},
			IP:               c.ClientIP(),
			AgenceCode:       claims.AgenceCode,
		})

		return audit.AFileDattente(tx, claims.AgenceCode, "comptes", "comptes_bancaires",
			audit.OpUpdate, id, maj)
	})
	if err != nil {
		reponse.Interne(c, err, "validerCompte")
		return
	}

	// Le client apprend la décision sur son téléphone, sans se déplacer.
	var client Client
	if err := s.db.First(&client, "id = ?", compte.ClientID).Error; err == nil {
		if req.Decision == "approuver" {
			notification.Envoyer(notification.Notification{
				UtilisateurID: client.UtilisateurID,
				Titre:         "Compte activé 🎉",
				Message: "Félicitations ! Votre compte " + compte.NumeroCompte +
					" est maintenant actif. Bienvenue chez MoneyLand Finances.",
				Type:    notification.TypeCompte,
				CibleID: &compte.ID,
			})
		} else {
			notification.Envoyer(notification.Notification{
				UtilisateurID: client.UtilisateurID,
				Titre:         "Demande d'ouverture refusée",
				Message: "Votre demande d'ouverture de compte n'a pas pu être acceptée : " +
					req.Motif + ". Rapprochez-vous de votre agence pour plus de détails.",
				Type:    notification.TypeCompte,
				CibleID: &compte.ID,
			})
		}
	}

	compte.Statut = nouveauStatut
	reponse.OK(c, compte)
}

type requeteValidationDocument struct {
	Valide *bool `json:"valide" binding:"required"`
}

func (s *Serveur) validerDocument(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		reponse.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteValidationDocument
	if err := c.ShouldBindJSON(&req); err != nil {
		reponse.Invalide(c, "Le statut de validation est requis", "CHAMPS_MANQUANTS")
		return
	}

	var doc DocumentKyc
	if err := s.db.First(&doc, "id = ?", id).Error; err != nil {
		reponse.Introuvable(c, "Document introuvable")
		return
	}

	// On ne valide pas une pièce qui n'a pas encore été déposée.
	if *req.Valide && doc.CheminFichier == "" {
		reponse.Invalide(c, "Cette pièce n'a pas encore été déposée par le client", "DOCUMENT_ABSENT")
		return
	}

	maj := map[string]any{"valide": *req.Valide}
	if *req.Valide {
		maintenant := time.Now()
		maj["valide_par"] = claims.UtilisateurID
		maj["valide_le"] = maintenant
		doc.ValidePar = &claims.UtilisateurID
		doc.ValideLe = &maintenant
	} else {
		maj["valide_par"] = nil
		maj["valide_le"] = nil
		doc.ValidePar = nil
		doc.ValideLe = nil
	}

	if err := s.db.Model(&DocumentKyc{}).Where("id = ?", id).Updates(maj).Error; err != nil {
		reponse.Interne(c, err, "validerDocument")
		return
	}

	doc.Valide = *req.Valide
	reponse.OK(c, doc)
}

// ─── Dépôt d'une pièce justificative ────────────────────────────────────────

type requeteDepotDocument struct {
	ClientID      string `json:"clientId" binding:"required"`
	CompteID      string `json:"compteId"`
	TypeDocument  string `json:"typeDocument" binding:"required"`
	CheminFichier string `json:"cheminFichier" binding:"required"`
}

func (s *Serveur) deposerDocument(c *gin.Context) {
	var req requeteDepotDocument
	if err := c.ShouldBindJSON(&req); err != nil {
		reponse.Invalide(c, "Les informations du document sont incomplètes", "CHAMPS_MANQUANTS")
		return
	}

	clientID, err := uuid.Parse(req.ClientID)
	if err != nil {
		reponse.Invalide(c, "Identifiant client invalide", "ID_INVALIDE")
		return
	}

	// Le document a été pré-inscrit à l'ouverture : on le complète.
	q := s.db.Model(&DocumentKyc{}).
		Where("client_id = ? AND type_document = ?", clientID, req.TypeDocument)
	if req.CompteID != "" {
		if compteID, err := uuid.Parse(req.CompteID); err == nil {
			q = q.Where("compte_id = ?", compteID)
		}
	}

	res := q.Updates(map[string]any{
		"chemin_fichier": req.CheminFichier,
		"valide":         false,
		"valide_par":     nil,
		"valide_le":      nil,
	})
	if res.Error != nil {
		reponse.Interne(c, res.Error, "deposerDocument")
		return
	}

	// Pièce hors liste standard : on la crée.
	if res.RowsAffected == 0 {
		doc := DocumentKyc{
			ClientID:      clientID,
			TypeDocument:  req.TypeDocument,
			CheminFichier: req.CheminFichier,
		}
		if req.CompteID != "" {
			if compteID, err := uuid.Parse(req.CompteID); err == nil {
				doc.CompteID = &compteID
			}
		}
		if err := s.db.Create(&doc).Error; err != nil {
			reponse.Interne(c, err, "deposerDocument/create")
			return
		}
		reponse.Cree(c, doc)
		return
	}

	reponse.OK(c, gin.H{"message": "Document enregistré"})
}

// ─── Consultation ───────────────────────────────────────────────────────────

func (s *Serveur) listerComptes(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	q := s.db.Model(&CompteBancaire{})
	if claims.Role != organisation.RoleDirectionGenerale {
		q = q.Where("agence_code = ?", claims.AgenceCode)
	}
	if clientID := c.Query("clientId"); clientID != "" {
		id, err := uuid.Parse(clientID)
		if err != nil {
			reponse.Invalide(c, "Identifiant client invalide", "ID_INVALIDE")
			return
		}
		q = q.Where("client_id = ?", id)
	}

	var comptes []CompteBancaire
	if err := q.Order("created_at DESC").Limit(200).Find(&comptes).Error; err != nil {
		reponse.Interne(c, err, "listerComptes")
		return
	}
	reponse.OK(c, comptes)
}

func (s *Serveur) detailCompte(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		reponse.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var compte CompteBancaire
	if err := s.db.First(&compte, "id = ?", id).Error; err != nil {
		reponse.Introuvable(c, "Compte introuvable")
		return
	}
	if claims.Role != organisation.RoleDirectionGenerale && compte.AgenceCode != claims.AgenceCode {
		reponse.Erreur(c, 403, "Ce compte appartient à une autre agence", "AGENCE_NON_AUTORISEE")
		return
	}

	var client Client
	if err := s.db.First(&client, "id = ?", compte.ClientID).Error; err != nil {
		reponse.Interne(c, err, "detailCompte/client")
		return
	}

	reponse.OK(c, gin.H{"compte": compte, "client": client})
}

type requeteSuspension struct {
	Motif string `json:"motif" binding:"required,min=5,max=500"`
}

func (s *Serveur) suspendreCompte(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		reponse.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteSuspension
	if err := c.ShouldBindJSON(&req); err != nil {
		reponse.Invalide(c, "Un motif d'au moins 5 caractères est requis", "MOTIF_REQUIS")
		return
	}

	var compte CompteBancaire
	if err := s.db.First(&compte, "id = ?", id).Error; err != nil {
		reponse.Introuvable(c, "Compte introuvable")
		return
	}
	if claims.Role != organisation.RoleDirectionGenerale && compte.AgenceCode != claims.AgenceCode {
		reponse.Erreur(c, 403, "Ce compte appartient à une autre agence", "AGENCE_NON_AUTORISEE")
		return
	}

	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&CompteBancaire{}).Where("id = ?", id).Updates(map[string]any{
			"statut":           CompteSuspendu,
			"motif_suspension": req.Motif,
		}).Error; err != nil {
			return err
		}
		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           "suspension_compte",
			SchemaCible:      "comptes",
			TableCible:       "comptes_bancaires",
			EnregistrementID: &id,
			Details:          map[string]any{"motif": req.Motif},
			IP:               c.ClientIP(),
			AgenceCode:       claims.AgenceCode,
		})
		return nil
	})
	if err != nil {
		reponse.Interne(c, err, "suspendreCompte")
		return
	}

	compte.Statut = CompteSuspendu
	compte.MotifSuspension = &req.Motif
	reponse.OK(c, compte)
}

// ─── Clients ────────────────────────────────────────────────────────────────

func (s *Serveur) rechercherClients(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	terme := strings.TrimSpace(c.Query("q"))
	if len(terme) < 2 {
		reponse.Invalide(c, "Saisissez au moins 2 caractères", "RECHERCHE_TROP_COURTE")
		return
	}

	motif := "%" + strings.ToLower(terme) + "%"
	q := s.db.Where(
		"LOWER(prenom) LIKE ? OR LOWER(nom) LIKE ? OR LOWER(numero_membre) LIKE ? OR telephone LIKE ?",
		motif, motif, motif, "%"+normaliserTelephone(terme)+"%",
	)
	if claims.Role != organisation.RoleDirectionGenerale {
		q = q.Where("agence_rattachement = ?", claims.AgenceCode)
	}

	var clients []Client
	if err := q.Order("nom, prenom").Limit(50).Find(&clients).Error; err != nil {
		reponse.Interne(c, err, "rechercherClients")
		return
	}
	reponse.OK(c, clients)
}

func (s *Serveur) detailClient(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		reponse.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var client Client
	if err := s.db.First(&client, "id = ?", id).Error; err != nil {
		reponse.Introuvable(c, "Client introuvable")
		return
	}
	if claims.Role != organisation.RoleDirectionGenerale && client.AgenceRattachement != claims.AgenceCode {
		reponse.Erreur(c, 403, "Ce client appartient à une autre agence", "AGENCE_NON_AUTORISEE")
		return
	}

	var comptes []CompteBancaire
	s.db.Where("client_id = ?", id).Order("created_at").Find(&comptes)

	var documents []DocumentKyc
	s.db.Where("client_id = ?", id).Order("type_document").Find(&documents)

	reponse.OK(c, FicheClient{Client: client, Comptes: comptes, Documents: documents})
}

// ─── Consultation interne (autres microservices) ────────────────────────────

// compteInterne sert aux services Transactions, Crédits et Cotisations qui ont
// besoin de lire un compte sans passer par les contrôles d'agence.
func (s *Serveur) compteInterne(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		reponse.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var compte CompteBancaire
	if err := s.db.First(&compte, "id = ?", id).Error; err != nil {
		reponse.Introuvable(c, "Compte introuvable")
		return
	}
	reponse.OK(c, compte)
}

// ─── Utilitaires ────────────────────────────────────────────────────────────

func normaliserTelephone(t string) string {
	var b strings.Builder
	for _, r := range t {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	s := b.String()
	if len(s) > 9 && strings.HasPrefix(s, "237") {
		s = s[3:]
	}
	return s
}

func optionnel(v string) *string {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	return &v
}

// formaterFcfa produit « 8 900 FCFA » pour les messages destinés aux agents.
func formaterFcfa(montant int64) string {
	s := ""
	negatif := montant < 0
	if negatif {
		montant = -montant
	}
	if montant == 0 {
		s = "0"
	}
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
