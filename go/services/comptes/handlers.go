package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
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

type Serveur struct {
	db *gorm.DB
}

// ─── Ouverture de compte ────────────────────────────────────────────────────

type requeteOuverture struct {
	// Le prenom et le nom sont facultatifs : le serveur complète depuis
	// auth.utilisateurs si le mobile envoie des valeurs vides ou absentes.
	Prenom    string `json:"prenom"`
	Nom       string `json:"nom"`
	Telephone string `json:"telephone" binding:"required"`
	// Repli pour les postes desktop historiques ; le mobile l'envoie aussi quand
	// il l'a en session, afin d'éviter une ouverture bloquée par un profil incomplet.
	DateNaissance string `json:"dateNaissance"`
	Email         string `json:"email"`
	LieuNaissance string `json:"lieuNaissance"`
	Nationalite   string `json:"nationalite"`
	Profession    string `json:"profession"`
	Adresse       string `json:"adresse"`

	// Numéro d'Identifiant Unique délivré par l'administration fiscale. Il est
	// saisi par le sociétaire — MoneyLand ne le génère jamais.
	Niu string `json:"niu"`

	TypeCompte       string `json:"typeCompte" binding:"required"`
	VersementInitial int64  `json:"versementInitial"`

	// Agence de rattachement du nouveau sociétaire. Seule la Direction
	// Générale peut la choisir ; pour tout autre poste elle est ignorée au
	// profit de l'agence du JWT, qu'un poste compromis ne peut pas falsifier.
	AgenceCode string `json:"agenceCode"`

	// Association et entreprise : chaque signataire doit fournir sa photo 4x4
	// et sa CNI recto-verso.
	NombreSignataires int `json:"nombreSignataires"`

	// Coordonnées GPS et adresse du domicile ou de l'activité, transmises par
	// le composant LocalisationDoc de l'application mobile.
	Localisation string `json:"localisation"`
}

func (s *Serveur) ouvrirCompte(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	var req requeteOuverture
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Tous les champs obligatoires doivent être renseignés", "CHAMPS_MANQUANTS")
		return
	}

	// L'agence vient du jeton, sauf pour la DG qui intervient sur tout le réseau.
	agenceCible := claims.AgenceCode
	if req.AgenceCode != "" && req.AgenceCode != claims.AgenceCode {
		if claims.Role != organisation.RoleDirectionGenerale {
			response.Erreur(c, 403,
				"Vous ne pouvez ouvrir un compte que pour votre agence", "AGENCE_NON_AUTORISEE")
			return
		}
		if !organisation.CodeAgenceValide(req.AgenceCode) {
			response.Invalide(c, "L'agence indiquée n'existe pas dans le réseau", "AGENCE_INVALIDE")
			return
		}
		agenceCible = req.AgenceCode
	}

	if !organisation.ProduitValide(req.TypeCompte) {
		response.Invalide(c, "Le type de compte demandé n'existe pas", "PRODUIT_INVALIDE")
		return
	}
	produit := organisation.CodeProduit(req.TypeCompte)
	conditions := organisation.Conditions[produit]

	// Association et entreprise : le bureau doit compter au moins un signataire,
	// dont on attend la photo 4x4 et la CNI recto-verso.
	if produit == organisation.ProduitCA || produit == organisation.ProduitCE {
		if req.NombreSignataires < 1 {
			response.Invalide(c,
				"Indiquez le nombre de signataires du compte", "SIGNATAIRES_REQUIS")
			return
		}
		if req.NombreSignataires > NombreSignatairesMax {
			response.Invalide(c,
				fmt.Sprintf("Un compte ne peut pas dépasser %d signataires", NombreSignatairesMax),
				"SIGNATAIRES_TROP_NOMBREUX")
			return
		}
	}

	// Aucun versement n'est exigé ici : le sociétaire dépose son dossier, il ne
	// règle qu'une fois celui-ci validé. Le montant dû est calculé et figé à ce
	// moment-là, dans validerCompte.
	montantAdhesion := conditions.MontantTotal + conditions.MinimumEnCompte

	tel := normaliserTelephone(req.Telephone)
	if len(tel) < 9 {
		response.Invalide(c, "Le numéro de téléphone est invalide", "TELEPHONE_INVALIDE")
		return
	}

	// Compléter les champs manquants depuis le profil existant.
	if req.Prenom == "" || req.Nom == "" || req.DateNaissance == "" {
		var profil struct {
			Prenom        string `gorm:"column:prenom"`
			Nom           string `gorm:"column:nom"`
			DateNaissance string `gorm:"column:date_naissance"`
		}
		s.db.Raw(`SELECT prenom, nom, TO_CHAR(date_naissance, 'YYYY-MM-DD') AS date_naissance FROM auth.utilisateurs WHERE id = ? LIMIT 1`, claims.UtilisateurID).Scan(&profil)
		if req.Prenom == "" {
			req.Prenom = profil.Prenom
		}
		if req.Nom == "" {
			req.Nom = profil.Nom
		}
		if req.DateNaissance == "" {
			req.DateNaissance = profil.DateNaissance
		}
	}

	dateNaissanceSQL, ok := normaliserDateNaissance(req.DateNaissance)
	if !ok {
		response.Invalide(c,
			"La date de naissance est obligatoire pour ouvrir un compte. Complétez votre profil puis réessayez.",
			"DATE_NAISSANCE_REQUISE")
		return
	}
	req.DateNaissance = dateNaissanceSQL

	// utilisateurID pointe vers auth.utilisateurs — source de vérité du client.
	var utilisateurID uuid.UUID
	var compte CompteBancaire

	err := s.db.Transaction(func(tx *gorm.DB) error {
		if claims.Role == organisation.RoleClient {
			// Client qui ouvre depuis le mobile : son ID est dans le JWT.
			utilisateurID = claims.UtilisateurID
		} else {
			// Guichetière : chercher le client par téléphone dans auth.utilisateurs.
			var row struct {
				ID uuid.UUID `gorm:"column:id"`
			}
			err := tx.Raw(
				`SELECT id FROM auth.utilisateurs WHERE telephone = ? AND type_acteur = 'client' LIMIT 1`, tel,
			).Scan(&row).Error
			if err != nil {
				return err
			}
			if row.ID == uuid.Nil {
				return fmt.Errorf("CLIENT_INEXISTANT")
			}
			utilisateurID = row.ID
		}

		// Un client bloqué ou désactivé ne peut plus rien ouvrir, même depuis
		// le mobile où il détient pourtant un jeton valide.
		if err := refuserSiClientRestreint(tx, utilisateurID); err != nil {
			return err
		}

		// Le NIU identifie une personne ou une entité unique auprès du fisc :
		// deux sociétaires distincts ne peuvent pas en partager un.
		if niu := strings.TrimSpace(req.Niu); niu != "" {
			var conflit int64
			if err := tx.Raw(
				`SELECT COUNT(*) FROM auth.utilisateurs WHERE niu = ? AND id != ?`,
				niu, utilisateurID,
			).Scan(&conflit).Error; err != nil {
				return err
			}
			if conflit > 0 {
				return fmt.Errorf("NIU_DEJA_UTILISE")
			}
		}

		// Compléter le profil d'identité du client (champs KYC collectés au
		// guichet). COALESCE(NULLIF(...)) : un champ laissé vide ne doit pas
		// effacer une donnée déjà saisie lors d'une ouverture précédente.
		if err := tx.Exec(
			`UPDATE auth.utilisateurs SET date_naissance = ?, lieu_naissance = ?,
			 nationalite = ?, profession = ?, adresse = ?,
			 niu = COALESCE(NULLIF(?, ''), niu)
			 WHERE id = ?`,
			optionnel(req.DateNaissance), optionnel(req.LieuNaissance),
			optionnel(req.Nationalite), optionnel(req.Profession), optionnel(req.Adresse),
			strings.TrimSpace(req.Niu),
			utilisateurID,
		).Error; err != nil {
			return err
		}

		// Un sociétaire ne détient qu'un compte par produit. Le mobile grise
		// déjà les produits ouverts, mais l'interface ne protège rien : une
		// requête directe, ou deux envois pendant une reprise hors-ligne,
		// créeraient un doublon que personne ne saurait démêler.
		//
		// Un dossier refusé ou un compte fermé ne compte pas : le client doit
		// pouvoir retenter sa demande.
		var doublons int64
		if err := tx.Model(&CompteBancaire{}).
			Where("utilisateur_id = ? AND type = ? AND statut NOT IN ?",
				utilisateurID, produit,
				[]StatutCompte{CompteRefuse, CompteFerme}).
			Count(&doublons).Error; err != nil {
			return err
		}
		if doublons > 0 {
			return fmt.Errorf("COMPTE_DEJA_OUVERT")
		}

		numeroCompte, err := prochainNumeroCompte(tx, agenceCible, produit)
		if err != nil {
			return err
		}

		// Le solde initial est le versement moins les frais d'adhésion.
		// Part sociale et fonds de solidarité sont ventilés par le service
		// Cotisations lors de la validation du compte.
		compte = CompteBancaire{
			UtilisateurID: utilisateurID,
			NumeroCompte:  numeroCompte,
			Type:          produit,
			// Solde nul : rien n'a encore été encaissé. Il sera crédité au
			// règlement, une fois le dossier approuvé.
			Solde:         0,
			Statut:        CompteEnAttente,
			AgenceCode:    agenceCible,
			MontantAPayer: montantAdhesion,
		}
		if loc := strings.TrimSpace(req.Localisation); loc != "" {
			compte.Localisation = &loc
		}
		if err := tx.Create(&compte).Error; err != nil {
			return err
		}

		// Les pièces attendues sont pré-inscrites, non validées : le chef
		// d'agence voit immédiatement ce qui manque.
		for _, typeDoc := range documentsRequis(produit, req.NombreSignataires) {
			doc := DocumentKyc{
				UtilisateurID: utilisateurID,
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
				"numeroCompte":  numeroCompte,
				"produit":       produit,
				"montantAPayer": montantAdhesion,
				"agence":        agenceCible,
			},
			IP:         c.ClientIP(),
			AgenceCode: agenceCible,
		})

		return audit.AFileDattente(tx, agenceCible, "comptes", "comptes_bancaires",
			audit.OpInsert, compte.ID, compte)
	})
	if err != nil {
		// Ces refus sont des règles métier, pas des pannes : les laisser
		// remonter en 500 afficherait « erreur serveur » à une guichetière
		// alors que le dossier est simplement irrecevable.
		switch {
		case err.Error() == "CLIENT_INEXISTANT":
			response.Invalide(c,
				"Aucun client inscrit avec ce numéro. Le client doit d'abord s'inscrire sur l'application mobile.",
				"CLIENT_INEXISTANT")
		case err.Error() == "COMPTE_DEJA_OUVERT":
			response.Invalide(c,
				"Ce client possède déjà un compte "+conditions.Libelle+
					". Un sociétaire ne peut détenir qu'un compte de chaque type.",
				"COMPTE_DEJA_OUVERT")
		case err.Error() == "NIU_DEJA_UTILISE":
			response.Invalide(c,
				"Ce numéro d'identification unique (NIU) est déjà enregistré pour un autre sociétaire.",
				"NIU_DEJA_UTILISE")
		case err.Error() == "CLIENT_DESACTIVE":
			response.Erreur(c, 403,
				"Le compte de ce client est désactivé : aucune ouverture n'est possible",
				"CLIENT_DESACTIVE")
		case strings.HasPrefix(err.Error(), "CLIENT_RESTREINT"):
			message := "Ce client est bloqué : aucune ouverture n'est possible"
			if motif := strings.TrimPrefix(err.Error(), "CLIENT_RESTREINT:"); motif != err.Error() && motif != "" {
				message += ". Motif : " + motif
			}
			response.Erreur(c, 403, message, "CLIENT_RESTREINT")
		default:
			response.Interne(c, err, "ouvrirCompte")
		}
		return
	}

	// Le client sait immédiatement que son dossier est entré dans le circuit.
	notification.Envoyer(notification.Notification{
		UtilisateurID: utilisateurID,
		Titre:         "Demande d'ouverture reçue",
		Message: "Votre demande d'ouverture de compte " + conditions.Libelle +
			" a bien été enregistrée. Elle sera examinée au guichet de votre agence.",
		Type:    notification.TypeCompte,
		CibleID: &compte.ID,
	})

	// Le guichet aussi : un dossier déposé depuis le mobile n'a personne pour
	// l'annoncer de vive voix. Sans cette notification, il ne serait découvert
	// qu'au prochain passage sur l'écran de vérification.
	nomClient := prenomNom(s.db, utilisateurID)
	// La guichetière reçoit un lien vers l'écran de vérification au guichet.
	s.notifierPersonnelAgence(
		agenceCible,
		[]organisation.Role{organisation.RoleGuichetiere},
		"Nouveau dossier à vérifier",
		nomClient+" demande un "+conditions.Libelle+" (compte "+compte.NumeroCompte+"). Vérifiez ses pièces au guichet.",
		"/comptes/verification?compteId="+compte.ID.String(),
		notification.TypeCompte,
	)
	// Le chef d'agence reçoit un lien vers son propre écran de validation.
	s.notifierPersonnelAgence(
		agenceCible,
		[]organisation.Role{
			organisation.RoleDirecteurAgence,
			organisation.RoleRepresentantDirecteur,
		},
		"Nouveau dossier à vérifier",
		nomClient+" demande un "+conditions.Libelle+" (compte "+compte.NumeroCompte+"). En attente de vérification au guichet.",
		"/comptes/validation?compteId="+compte.ID.String(),
		notification.TypeCompte,
	)

	// La Direction Générale suit l'activité de tout le réseau depuis le siège.
	s.notifierDirectionGenerale(
		agenceCible,
		"Nouvelle demande d'ouverture",
		nomClient+" — "+conditions.Libelle+" ("+formaterFcfa(montantAdhesion)+" à régler après validation).",
		"/comptes/verification?compteId="+compte.ID.String(),
	)

	response.Cree(c, gin.H{"utilisateurId": utilisateurID, "compte": compte})
}

// ─── Transmission au chef d'agence (guichetière) ────────────────────────────

// transmettreDossier fait passer un dossier du guichet au bureau du chef
// d'agence. La guichetière atteste ici que les pièces physiques ont été vues
// et validées une à une — c'est le prérequis de la transmission.
func (s *Serveur) transmettreDossier(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var compte CompteBancaire
	if err := s.db.First(&compte, "id = ?", id).Error; err != nil {
		response.Introuvable(c, "Dossier introuvable")
		return
	}
	if compte.AgenceCode != claims.AgenceCode && claims.Role != organisation.RoleDirectionGenerale {
		response.Erreur(c, 403, "Ce dossier appartient à une autre agence", "AGENCE_NON_AUTORISEE")
		return
	}
	if compte.Statut != CompteEnAttente {
		response.Invalide(c, "Ce dossier n'est plus au guichet", "DEJA_TRANSMIS")
		return
	}

	// Aucune transmission avec des pièces manquantes ou non validées : le chef
	// d'agence ne doit recevoir que des dossiers complets.
	var incomplets int64
	s.db.Model(&DocumentKyc{}).
		Where("compte_id = ? AND (valide = false OR chemin_fichier = '')", id).
		Count(&incomplets)
	if incomplets > 0 {
		response.Invalide(c,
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
		response.Interne(c, err, "transmettreDossier")
		return
	}

	notification.Envoyer(notification.Notification{
		UtilisateurID: compte.UtilisateurID,
		Titre:         "Dossier vérifié",
		Message: "Vos pièces justificatives ont été vérifiées au guichet. " +
			"Votre dossier est maintenant chez le chef d'agence pour validation finale.",
		Type:    notification.TypeCompte,
		CibleID: &compte.ID,
	})

	nomClient := prenomNom(s.db, compte.UtilisateurID)
	// L'agence du dossier, pas celle de qui transmet : la DG peut transmettre
	// un dossier depuis le siège, sans quoi les chefs de l'agence concernée ne
	// seraient jamais notifiés.
	s.notifierChefsAgence(
		compte.AgenceCode,
		"Dossier à valider",
		nomClient+" — dossier vérifié au guichet et prêt pour validation.",
		"/comptes/validation?compteId="+id.String(),
	)

	compte.Statut = CompteTransmisChef
	compte.VerifiePar = &claims.UtilisateurID
	compte.VerifieLe = &maintenant
	response.OK(c, compte)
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
	// Les dossiers les plus récents en tête : c'est le travail qui vient
	// d'arriver que l'agent doit voir en premier.
	if err := q.Order("created_at DESC").Limit(200).Find(&comptes).Error; err != nil {
		response.Interne(c, err, "dossiersEnAttente/comptes")
		return
	}

	if len(comptes) == 0 {
		response.OK(c, []DossierAValider{})
		return
	}

	utilisateurIDs := make([]uuid.UUID, 0, len(comptes))
	compteIDs := make([]uuid.UUID, 0, len(comptes))
	for _, compte := range comptes {
		utilisateurIDs = append(utilisateurIDs, compte.UtilisateurID)
		compteIDs = append(compteIDs, compte.ID)
	}

	type ligneAuth struct {
		ID               uuid.UUID `gorm:"column:id"`
		Prenom           string    `gorm:"column:prenom"`
		Nom              string    `gorm:"column:nom"`
		Telephone        string    `gorm:"column:telephone"`
		Email            *string   `gorm:"column:email"`
		AgenceCode       string    `gorm:"column:agence_code"`
		Actif            bool      `gorm:"column:actif"`
		Racine           string    `gorm:"column:racine"`
		NumeroSocietaire *string   `gorm:"column:numero_societaire"`
		PhotoProfil      *string   `gorm:"column:photo_profil"`
		CreatedAt        time.Time `gorm:"column:created_at"`
	}
	var lignes []ligneAuth
	if err := s.db.Raw(
		`SELECT id, prenom, nom, telephone, email, agence_code, actif, racine, numero_societaire, photo_profil, created_at
		 FROM auth.utilisateurs WHERE id IN (?)`, utilisateurIDs,
	).Scan(&lignes).Error; err != nil {
		response.Interne(c, err, "dossiersEnAttente/clients")
		return
	}
	parUtilisateur := make(map[uuid.UUID]ClientAuth, len(lignes))
	for _, l := range lignes {
		parUtilisateur[l.ID] = ClientAuth{
			ID: l.ID, Prenom: l.Prenom, Nom: l.Nom, Telephone: l.Telephone,
			Email: l.Email, Agence: l.AgenceCode, Actif: l.Actif,
			Racine: l.Racine, NumeroSocietaire: l.NumeroSocietaire, PhotoProfil: l.PhotoProfil,
			CreatedAt: l.CreatedAt,
		}
	}

	var rawDocs []DocumentKyc
	if err := s.db.Where("compte_id IN ?", compteIDs).
		Order("type_document").Find(&rawDocs).Error; err != nil {
		response.Interne(c, err, "dossiersEnAttente/documents")
		return
	}
	// Dédoublonnage par (compte_id, type_document) : on garde la ligne avec
	// un fichier déposé si plusieurs lignes existent pour le même couple
	// (cas où televerserDocument a créé une ligne en plus de la ligne pré-inscrite).
	type cleDoc struct {
		compteID     uuid.UUID
		typeDocument string
	}
	meilleur := make(map[cleDoc]DocumentKyc, len(rawDocs))
	for _, doc := range rawDocs {
		if doc.CompteID == nil {
			continue
		}
		k := cleDoc{*doc.CompteID, doc.TypeDocument}
		prev, ok := meilleur[k]
		if !ok || (prev.CheminFichier == "" && doc.CheminFichier != "") {
			meilleur[k] = doc
		}
	}
	parCompte := make(map[uuid.UUID][]DocumentKyc, len(comptes))
	for _, doc := range meilleur {
		parCompte[*doc.CompteID] = append(parCompte[*doc.CompteID], doc)
	}

	dossiers := make([]DossierAValider, 0, len(comptes))
	for _, compte := range comptes {
		client, connu := parUtilisateur[compte.UtilisateurID]
		if !connu {
			log.Printf("warning: account %s references unknown utilisateur %s", compte.ID, compte.UtilisateurID)
			continue
		}
		dossiers = append(dossiers, DossierAValider{
			Client:    client,
			Compte:    compte,
			Documents: parCompte[compte.ID],
		})
	}

	response.OK(c, dossiers)
}

type requeteValidation struct {
	Decision string `json:"decision" binding:"required,oneof=approuver rejeter"`
	Motif    string `json:"motif"`
}

func (s *Serveur) validerCompte(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteValidation
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "La décision doit être « approuver » ou « rejeter »", "DECISION_INVALIDE")
		return
	}
	if req.Decision == "rejeter" && strings.TrimSpace(req.Motif) == "" {
		response.Invalide(c, "Un motif est obligatoire pour rejeter un dossier", "MOTIF_REQUIS")
		return
	}

	var compte CompteBancaire
	if err := s.db.First(&compte, "id = ?", id).Error; err != nil {
		response.Introuvable(c, "Compte introuvable")
		return
	}

	if claims.Role != organisation.RoleDirectionGenerale && compte.AgenceCode != claims.AgenceCode {
		response.Erreur(c, 403, "Ce dossier appartient à une autre agence", "AGENCE_NON_AUTORISEE")
		return
	}

	// Le chef d'agence ne tranche que les dossiers passés par le guichet : un
	// dossier encore en_attente n'a pas été vérifié par la guichetière.
	if compte.Statut != CompteTransmisChef {
		if compte.Statut == CompteEnAttente {
			response.Invalide(c,
				"Ce dossier n'a pas encore été vérifié au guichet. La guichetière doit d'abord contrôler les pièces et transmettre le dossier.",
				"NON_TRANSMIS")
			return
		}
		response.Invalide(c, "Ce dossier a déjà été traité", "DEJA_TRAITE")
		return
	}

	// Un compte ne s'active que si toutes les pièces sont validées.
	if req.Decision == "approuver" {
		var manquants int64
		s.db.Model(&DocumentKyc{}).Where("compte_id = ? AND valide = false", id).Count(&manquants)
		if manquants > 0 {
			response.Invalide(c,
				"Toutes les pièces justificatives doivent être validées avant d'activer le compte",
				"DOCUMENTS_INCOMPLETS")
			return
		}
	}

	// Approuver n'active pas le compte : il ouvre la fenêtre de paiement.
	// Le sociétaire n'a réglé rien jusqu'ici, c'est maintenant qu'il doit le
	// faire, et le compte ne vit qu'une fois l'argent encaissé.
	nouveauStatut := CompteAttentePaiement
	if req.Decision == "rejeter" {
		nouveauStatut = CompteRefuse
	}
	echeance := time.Now().Add(DelaiPaiement)

	maintenant := time.Now()
	err = s.db.Transaction(func(tx *gorm.DB) error {
		maj := map[string]any{
			"statut":     nouveauStatut,
			"valide_par": claims.UtilisateurID,
			"valide_le":  maintenant,
		}
		if req.Decision == "rejeter" {
			maj["motif_refus"] = req.Motif
		} else {
			maj["paiement_avant"] = echeance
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
		response.Interne(c, err, "validerCompte")
		return
	}

	// Le client apprend la décision sur son téléphone, sans se déplacer.
	if req.Decision == "approuver" {
		// Le message porte le montant et l'échéance : le sociétaire ne doit pas
		// avoir à rouvrir l'application pour savoir combien et jusqu'à quand.
		notification.Envoyer(notification.Notification{
			UtilisateurID: compte.UtilisateurID,
			Titre:         "Demande approuvée — règlement attendu",
			Message: "Votre dossier est accepté. Réglez " +
				formaterFcfa(compte.MontantAPayer) + " avant le " +
				echeance.Format("02/01/2006 à 15h04") +
				" pour activer votre compte " + compte.NumeroCompte + ".",
			Type:    notification.TypeCompte,
			CibleID: &compte.ID,
		})
	} else {
		notification.Envoyer(notification.Notification{
			UtilisateurID: compte.UtilisateurID,
			Titre:         "Demande d'ouverture refusée",
			Message: "Votre demande d'ouverture de compte n'a pas pu être acceptée : " +
				req.Motif + ". Rapprochez-vous de votre agence pour plus de détails.",
			Type:    notification.TypeCompte,
			CibleID: &compte.ID,
		})
	}

	compte.Statut = nouveauStatut
	response.OK(c, compte)
}

type requeteValidationDocument struct {
	Valide *bool `json:"valide" binding:"required"`
}

func (s *Serveur) validerDocument(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteValidationDocument
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Le statut de validation est requis", "CHAMPS_MANQUANTS")
		return
	}

	var doc DocumentKyc
	if err := s.db.First(&doc, "id = ?", id).Error; err != nil {
		response.Introuvable(c, "Document introuvable")
		return
	}

	// On ne valide pas une pièce qui n'a pas encore été déposée.
	if *req.Valide && doc.CheminFichier == "" {
		response.Invalide(c, "Cette pièce n'a pas encore été déposée par le client", "DOCUMENT_ABSENT")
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
		response.Interne(c, err, "validerDocument")
		return
	}

	doc.Valide = *req.Valide
	response.OK(c, doc)
}

// ─── Dépôt d'une pièce justificative ────────────────────────────────────────

type requeteDepotDocument struct {
	UtilisateurID string `json:"utilisateurId" binding:"required"`
	CompteID      string `json:"compteId"`
	TypeDocument  string `json:"typeDocument" binding:"required"`
	CheminFichier string `json:"cheminFichier" binding:"required"`
}

func (s *Serveur) deposerDocument(c *gin.Context) {
	var req requeteDepotDocument
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Les informations du document sont incomplètes", "CHAMPS_MANQUANTS")
		return
	}

	utilisateurID, err := uuid.Parse(req.UtilisateurID)
	if err != nil {
		response.Invalide(c, "Identifiant utilisateur invalide", "ID_INVALIDE")
		return
	}

	// Le document a été pré-inscrit à l'ouverture : on le complète.
	q := s.db.Model(&DocumentKyc{}).
		Where("utilisateur_id = ? AND type_document = ?", utilisateurID, req.TypeDocument)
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
		response.Interne(c, res.Error, "deposerDocument")
		return
	}

	// Pièce hors liste standard : on la crée.
	if res.RowsAffected == 0 {
		doc := DocumentKyc{
			UtilisateurID: utilisateurID,
			TypeDocument:  req.TypeDocument,
			CheminFichier: req.CheminFichier,
		}
		if req.CompteID != "" {
			if compteID, err := uuid.Parse(req.CompteID); err == nil {
				doc.CompteID = &compteID
			}
		}
		if err := s.db.Create(&doc).Error; err != nil {
			response.Interne(c, err, "deposerDocument/create")
			return
		}

		s.verifierAuthenticiteDocument(doc.ID, doc.CheminFichier)
		if req.TypeDocument == "selfie" {
			s.verifierVivaciteSelfie(utilisateurID, doc.CheminFichier)
		}
		s.declencherVerificationIdentite(utilisateurID)

		response.Cree(c, doc)
		return
	}

	// L'analyse part une fois la pièce enregistrée, sans faire attendre le
	// client : la comparaison faciale ne se déclenche que lorsque le selfie et
	// la CNI sont tous deux présents.
	if doc, ok := documentDe(s.db, utilisateurID, req.TypeDocument); ok {
		s.verifierAuthenticiteDocument(doc.ID, req.CheminFichier)
	}
	if req.TypeDocument == "selfie" {
		s.verifierVivaciteSelfie(utilisateurID, req.CheminFichier)
	}
	s.declencherVerificationIdentite(utilisateurID)

	response.OK(c, gin.H{"message": "Document enregistré"})
}

// rechercherMembre résout un destinataire de virement ou un membre de
// tontine à partir de son numéro de téléphone.
//
// Volontairement minimal : contrairement à /clients/recherche (réservée au
// personnel), n'importe quel utilisateur authentifié peut l'appeler pour
// envoyer de l'argent à un autre sociétaire — mais elle ne renvoie que
// l'identité et le compte actif trouvé, jamais les données KYC ou les
// restrictions d'un tiers.
func (s *Serveur) rechercherMembre(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	tel := normaliserTelephone(c.Query("telephone"))
	if len(tel) < 8 {
		response.Invalide(c, "Numéro de téléphone invalide", "TELEPHONE_INVALIDE")
		return
	}

	var trouve struct {
		ID               uuid.UUID `gorm:"column:id"`
		Prenom           string    `gorm:"column:prenom"`
		Nom              string    `gorm:"column:nom"`
		Telephone        string    `gorm:"column:telephone"`
		AgenceCode       string    `gorm:"column:agence_code"`
		Actif            bool      `gorm:"column:actif"`
		NumeroSocietaire *string   `gorm:"column:numero_societaire"`
	}
	err := s.db.Raw(
		`SELECT id, prenom, nom, telephone, agence_code, actif, numero_societaire
		 FROM auth.utilisateurs WHERE telephone = ? AND type_acteur = 'client' LIMIT 1`, tel,
	).Scan(&trouve).Error
	if err != nil {
		response.Interne(c, err, "rechercherMembre")
		return
	}
	if trouve.ID == uuid.Nil || !trouve.Actif || trouve.ID == claims.UtilisateurID {
		response.OK(c, nil)
		return
	}

	var compteActifID *uuid.UUID
	var compte CompteBancaire
	if err := s.db.Where("utilisateur_id = ? AND statut = ?", trouve.ID, CompteActif).
		Order("created_at").First(&compte).Error; err == nil {
		compteActifID = &compte.ID
	}

	numero := ""
	if trouve.NumeroSocietaire != nil {
		numero = *trouve.NumeroSocietaire
	}

	response.OK(c, gin.H{
		"id":                 trouve.ID,
		"prenom":             trouve.Prenom,
		"nom":                trouve.Nom,
		"telephone":          trouve.Telephone,
		"numeroSocietaire":   numero,
		"agenceRattachement": trouve.AgenceCode,
		"compteActifId":      compteActifID,
	})
}

// ─── Consultation ───────────────────────────────────────────────────────────

func (s *Serveur) listerComptes(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	q := s.db.Model(&CompteBancaire{})

	if claims.Role == organisation.RoleClient {
		// Un client ne voit que ses propres comptes, et l'identité vient du
		// jeton — jamais de l'URL. Le filtre par agence ne suffirait pas : il
		// laisserait un client lire les comptes de tous les sociétaires de son
		// agence en appelant simplement GET /comptes.
		q = q.Where("utilisateur_id = ?", claims.UtilisateurID)
	} else {
		if claims.Role != organisation.RoleDirectionGenerale {
			q = q.Where("agence_code = ?", claims.AgenceCode)
		}
		// Le personnel peut cibler un sociétaire. « clientId » est le nom
		// employé par les applications ; « utilisateurId » reste accepté pour
		// ne pas casser les appels existants.
		cible := c.Query("clientId")
		if cible == "" {
			cible = c.Query("utilisateurId")
		}
		if cible != "" {
			id, err := uuid.Parse(cible)
			if err != nil {
				response.Invalide(c, "Identifiant client invalide", "ID_INVALIDE")
				return
			}
			q = q.Where("utilisateur_id = ?", id)
		}
	}

	var comptes []CompteBancaire
	if err := q.Order("created_at DESC").Limit(200).Find(&comptes).Error; err != nil {
		response.Interne(c, err, "listerComptes")
		return
	}

	if len(comptes) == 0 {
		response.OK(c, []CompteListe{})
		return
	}

	ids := make([]uuid.UUID, len(comptes))
	for i, cb := range comptes {
		ids[i] = cb.UtilisateurID
	}
	var noms []struct {
		ID     uuid.UUID `gorm:"column:id"`
		Prenom string    `gorm:"column:prenom"`
		Nom    string    `gorm:"column:nom"`
	}
	s.db.Raw(`SELECT id, prenom, nom FROM auth.utilisateurs WHERE id IN (?)`, ids).Scan(&noms)
	parID := make(map[uuid.UUID][2]string, len(noms))
	for _, n := range noms {
		parID[n.ID] = [2]string{n.Prenom, n.Nom}
	}

	resultat := make([]CompteListe, len(comptes))
	for i, cb := range comptes {
		n := parID[cb.UtilisateurID]
		resultat[i] = CompteListe{CompteBancaire: cb, ClientPrenom: n[0], ClientNom: n[1]}
	}
	response.OK(c, resultat)
}

func (s *Serveur) detailCompte(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var compte CompteBancaire
	if err := s.db.First(&compte, "id = ?", id).Error; err != nil {
		response.Introuvable(c, "Compte introuvable")
		return
	}
	if claims.Role != organisation.RoleDirectionGenerale && compte.AgenceCode != claims.AgenceCode {
		response.Erreur(c, 403, "Ce compte appartient à une autre agence", "AGENCE_NON_AUTORISEE")
		return
	}

	var cl struct {
		ID               uuid.UUID `gorm:"column:id"`
		Prenom           string    `gorm:"column:prenom"`
		Nom              string    `gorm:"column:nom"`
		Telephone        string    `gorm:"column:telephone"`
		Email            *string   `gorm:"column:email"`
		AgenceCode       string    `gorm:"column:agence_code"`
		Actif            bool      `gorm:"column:actif"`
		Racine           string    `gorm:"column:racine"`
		NumeroSocietaire *string   `gorm:"column:numero_societaire"`
		PhotoProfil      *string   `gorm:"column:photo_profil"`
		CreatedAt        time.Time `gorm:"column:created_at"`
	}
	s.db.Raw(`SELECT id, prenom, nom, telephone, email, agence_code, actif, racine, numero_societaire, photo_profil, created_at
	          FROM auth.utilisateurs WHERE id = ?`, compte.UtilisateurID).Scan(&cl)
	client := ClientAuth{
		ID: cl.ID, Prenom: cl.Prenom, Nom: cl.Nom, Telephone: cl.Telephone,
		Email: cl.Email, Agence: cl.AgenceCode, Actif: cl.Actif,
		Racine: cl.Racine, NumeroSocietaire: cl.NumeroSocietaire, PhotoProfil: cl.PhotoProfil,
		CreatedAt: cl.CreatedAt,
	}
	response.OK(c, gin.H{"compte": compte, "client": client})
}

type requeteSuspension struct {
	Motif string `json:"motif" binding:"required,min=5,max=500"`
}

func (s *Serveur) suspendreCompte(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteSuspension
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Un motif d'au moins 5 caractères est requis", "MOTIF_REQUIS")
		return
	}

	var compte CompteBancaire
	if err := s.db.First(&compte, "id = ?", id).Error; err != nil {
		response.Introuvable(c, "Compte introuvable")
		return
	}
	if claims.Role != organisation.RoleDirectionGenerale && compte.AgenceCode != claims.AgenceCode {
		response.Erreur(c, 403, "Ce compte appartient à une autre agence", "AGENCE_NON_AUTORISEE")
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
		response.Interne(c, err, "suspendreCompte")
		return
	}

	compte.Statut = CompteSuspendu
	compte.MotifSuspension = &req.Motif
	response.OK(c, compte)
}

// ─── Clients ────────────────────────────────────────────────────────────────

func (s *Serveur) rechercherClients(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	terme := strings.TrimSpace(c.Query("q"))

	limite := 500
	if l := c.Query("limite"); l != "" {
		if n, err := fmt.Sscanf(l, "%d", &limite); n != 1 || err != nil || limite < 1 || limite > 2000 {
			limite = 500
		}
	}

	// Source de vérité : auth.utilisateurs où type_acteur = 'client'.
	type ligneClient struct {
		ID                 uuid.UUID  `gorm:"column:id"`
		Prenom             string     `gorm:"column:prenom"`
		Nom                string     `gorm:"column:nom"`
		Telephone          string     `gorm:"column:telephone"`
		Email              *string    `gorm:"column:email"`
		AgenceCode         string     `gorm:"column:agence_code"`
		Actif              bool       `gorm:"column:actif"`
		CreatedAt          time.Time  `gorm:"column:created_at"`
		Racine             string     `gorm:"column:racine"`
		NumeroSocietaire   *string    `gorm:"column:numero_societaire"`
		Niu                *string    `gorm:"column:niu"`
		PhotoProfil        *string    `gorm:"column:photo_profil"`
		VerifieIa          bool       `gorm:"column:verifie_ia"`
		LectureSeuleJusqua *time.Time `gorm:"column:lecture_seule_jusqua"`
		MotifRestriction   *string    `gorm:"column:motif_restriction"`
		PartsSociales      int64      `gorm:"column:parts_sociales"`
		DossiersEnAttente  int        `gorm:"column:dossiers_en_attente"`
	}

	// Les parts sociales décident de la qualité de membre. Elles vivent dans le
	// schéma cotisations : on les agrège ici plutôt que de faire une requête par
	// client, qui rendrait la liste inutilisable.
	rawSQL := `
		SELECT u.id, u.prenom, u.nom, u.telephone, u.email, u.agence_code, u.actif,
		       u.created_at, u.racine, u.numero_societaire, u.niu, u.photo_profil,
		       u.verifie_ia, u.lecture_seule_jusqua, u.motif_restriction,
		       COALESCE(p.total, 0) AS parts_sociales,
		       COALESCE(d.en_attente, 0) AS dossiers_en_attente
		FROM auth.utilisateurs u
		LEFT JOIN (
		    SELECT client_id, SUM(montant_total) AS total
		    FROM cotisations.souscriptions_parts
		    WHERE statut = 'actif'
		    GROUP BY client_id
		) p ON p.client_id = u.id
		LEFT JOIN (
		    -- Dossiers encore dans le circuit de validation : le guichet doit
		    -- les repérer depuis la liste, sans ouvrir chaque fiche.
		    SELECT utilisateur_id, COUNT(*) AS en_attente
		    FROM comptes.comptes_bancaires
		    WHERE statut IN ('en_attente', 'transmis_chef')
		    GROUP BY utilisateur_id
		) d ON d.utilisateur_id = u.id
		WHERE u.type_acteur = 'client'`
	var args []interface{}

	if claims.Role != organisation.RoleDirectionGenerale {
		rawSQL += " AND u.agence_code = ?"
		args = append(args, claims.AgenceCode)
	}
	if terme != "" {
		motif := "%" + strings.ToLower(terme) + "%"
		rawSQL += ` AND (LOWER(u.prenom) LIKE ? OR LOWER(u.nom) LIKE ?
			OR u.telephone LIKE ? OR LOWER(u.numero_societaire) LIKE ?
			OR LOWER(u.niu) LIKE ?)`
		args = append(args, motif, motif, "%"+normaliserTelephone(terme)+"%", motif, motif)
	}

	// Filtre par état. La règle vit ici et nulle part ailleurs : le desktop
	// affiche ce que le serveur a tranché.
	switch c.Query("etat") {
	case "actif":
		rawSQL += " AND u.actif = true AND (u.lecture_seule_jusqua IS NULL OR u.lecture_seule_jusqua <= NOW())"
	case "restreint":
		rawSQL += " AND u.actif = true AND u.lecture_seule_jusqua > NOW()"
	case "desactive":
		rawSQL += " AND u.actif = false"
	}

	// Filtre par qualité : la part sociale complète fait le membre.
	switch c.Query("qualite") {
	case "membre":
		rawSQL += " AND COALESCE(p.total, 0) >= ?"
		args = append(args, organisation.PartSocialeMembreComplete)
	case "usager":
		rawSQL += " AND COALESCE(p.total, 0) < ?"
		args = append(args, organisation.PartSocialeMembreComplete)
	}

	rawSQL += " ORDER BY u.nom, u.prenom LIMIT ?"
	args = append(args, limite)

	var lignes []ligneClient
	if err := s.db.Raw(rawSQL, args...).Scan(&lignes).Error; err != nil {
		response.Interne(c, err, "rechercherClients")
		return
	}

	clients := make([]ClientAuth, 0, len(lignes))
	for _, l := range lignes {
		clients = append(clients, ClientAuth{
			ID:                 l.ID,
			Prenom:             l.Prenom,
			Nom:                l.Nom,
			Telephone:          l.Telephone,
			Email:              l.Email,
			Agence:             l.AgenceCode,
			Actif:              l.Actif,
			CreatedAt:          l.CreatedAt,
			Racine:             l.Racine,
			NumeroSocietaire:   l.NumeroSocietaire,
			Niu:                l.Niu,
			PhotoProfil:        l.PhotoProfil,
			VerifieIa:          l.VerifieIa,
			LectureSeuleJusqua: l.LectureSeuleJusqua,
			MotifRestriction:   l.MotifRestriction,
			Etat:               EtatClient(l.Actif, l.LectureSeuleJusqua),
			PartsSociales:      l.PartsSociales,
			Qualite:            QualiteClient(l.PartsSociales),
			DossiersEnAttente:  l.DossiersEnAttente,
		})
	}

	response.OK(c, clients)
}

func (s *Serveur) detailClient(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	// Source de vérité : auth.utilisateurs.
	type ficheAuth struct {
		ID                 uuid.UUID  `gorm:"column:id"`
		Prenom             string     `gorm:"column:prenom"`
		Nom                string     `gorm:"column:nom"`
		Telephone          string     `gorm:"column:telephone"`
		Email              *string    `gorm:"column:email"`
		AgenceCode         string     `gorm:"column:agence_code"`
		Actif              bool       `gorm:"column:actif"`
		CreatedAt          time.Time  `gorm:"column:created_at"`
		Racine             string     `gorm:"column:racine"`
		NumeroSocietaire   *string    `gorm:"column:numero_societaire"`
		Niu                *string    `gorm:"column:niu"`
		PhotoProfil        *string    `gorm:"column:photo_profil"`
		VerifieIa          bool       `gorm:"column:verifie_ia"`
		LectureSeuleJusqua *time.Time `gorm:"column:lecture_seule_jusqua"`
		MotifRestriction   *string    `gorm:"column:motif_restriction"`
		PartsSociales      int64      `gorm:"column:parts_sociales"`
	}

	var fiche ficheAuth
	err = s.db.Raw(`
		SELECT u.id, u.prenom, u.nom, u.telephone, u.email, u.agence_code, u.actif,
		       u.created_at, u.racine, u.numero_societaire, u.niu, u.photo_profil,
		       u.verifie_ia, u.lecture_seule_jusqua, u.motif_restriction,
		       COALESCE((
		           SELECT SUM(montant_total) FROM cotisations.souscriptions_parts
		           WHERE client_id = u.id AND statut = 'actif'
		       ), 0) AS parts_sociales
		FROM auth.utilisateurs u
		WHERE u.type_acteur = 'client' AND u.id = ?
	`, id).Scan(&fiche).Error
	if err != nil || fiche.ID == uuid.Nil {
		response.Introuvable(c, "Client introuvable")
		return
	}

	if claims.Role != organisation.RoleDirectionGenerale && fiche.AgenceCode != claims.AgenceCode {
		response.Erreur(c, 403, "Ce client appartient à une autre agence", "AGENCE_NON_AUTORISEE")
		return
	}

	client := ClientAuth{
		ID: fiche.ID, Prenom: fiche.Prenom, Nom: fiche.Nom, Telephone: fiche.Telephone,
		Email: fiche.Email, Agence: fiche.AgenceCode, Actif: fiche.Actif,
		CreatedAt: fiche.CreatedAt, Racine: fiche.Racine,
		NumeroSocietaire: fiche.NumeroSocietaire, Niu: fiche.Niu,
		PhotoProfil:        fiche.PhotoProfil,
		VerifieIa:          fiche.VerifieIa,
		LectureSeuleJusqua: fiche.LectureSeuleJusqua,
		MotifRestriction:   fiche.MotifRestriction,
		PartsSociales:      fiche.PartsSociales,
		Qualite:            QualiteClient(fiche.PartsSociales),
		Etat:               EtatClient(fiche.Actif, fiche.LectureSeuleJusqua),
	}

	comptes := make([]CompteBancaire, 0)
	documents := make([]DocumentKyc, 0)
	s.db.Where("utilisateur_id = ?", id).Order("created_at").Find(&comptes)
	s.db.Where("utilisateur_id = ?", id).Order("type_document").Find(&documents)

	response.OK(c, FicheClient{Client: client, Comptes: comptes, Documents: documents})
}

// ─── Modification et suppression de client ──────────────────────────────────

type requeteModificationClient struct {
	Prenom        string `json:"prenom" binding:"required,min=2,max=100"`
	Nom           string `json:"nom" binding:"required,min=2,max=100"`
	Telephone     string `json:"telephone" binding:"required"`
	Email         string `json:"email"`
	Adresse       string `json:"adresse"`
	Profession    string `json:"profession"`
	Nationalite   string `json:"nationalite"`
	LieuNaissance string `json:"lieuNaissance"`
	DateNaissance string `json:"dateNaissance"`
	// Numéro fiscal d'État, saisi par le sociétaire.
	Niu string `json:"niu"`

	// Réservés à la Direction Générale : transférer un sociétaire d'agence ou
	// réinitialiser son code d'accès dépasse les prérogatives d'un chef
	// d'agence, qui n'a autorité que sur la sienne.
	AgenceCode string `json:"agenceCode"`
	CodePin    string `json:"codePin"`
}

func (s *Serveur) modifierClient(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteModificationClient
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Données incomplètes ou invalides", "CHAMPS_MANQUANTS")
		return
	}

	// modifierClient met à jour auth.utilisateurs (source de vérité).
	var agenceClient struct {
		AgenceCode string `gorm:"column:agence_code"`
	}
	if err := s.db.Raw(
		`SELECT agence_code FROM auth.utilisateurs WHERE id = ? AND type_acteur = 'client'`, id,
	).Scan(&agenceClient).Error; err != nil || agenceClient.AgenceCode == "" {
		response.Introuvable(c, "Client introuvable")
		return
	}
	if claims.Role != organisation.RoleDirectionGenerale && agenceClient.AgenceCode != claims.AgenceCode {
		response.Erreur(c, 403, "Ce client appartient à une autre agence", "AGENCE_NON_AUTORISEE")
		return
	}

	tel := normaliserTelephone(req.Telephone)
	if len(tel) < 9 {
		response.Invalide(c, "Le numéro de téléphone est invalide", "TELEPHONE_INVALIDE")
		return
	}

	// Le numéro de téléphone identifie le client à la connexion : deux
	// sociétaires ne peuvent pas le partager.
	var conflits int64
	if err := s.db.Raw(
		`SELECT COUNT(*) FROM auth.utilisateurs WHERE telephone = ? AND id <> ?`, tel, id,
	).Scan(&conflits).Error; err != nil {
		response.Interne(c, err, "modifierClient/telephone")
		return
	}
	if conflits > 0 {
		response.Invalide(c, "Ce numéro de téléphone est déjà utilisé", "TELEPHONE_EXISTANT")
		return
	}

	if err := s.db.Exec(
		`UPDATE auth.utilisateurs SET prenom=?, nom=?, telephone=?, email=COALESCE(NULLIF(?,''),email),
		 adresse=COALESCE(NULLIF(?,''),adresse), profession=COALESCE(NULLIF(?,''),profession),
		 nationalite=COALESCE(NULLIF(?,''),nationalite), lieu_naissance=COALESCE(NULLIF(?,''),lieu_naissance),
		 date_naissance=COALESCE(NULLIF(?,'')::date, date_naissance),
		 niu=COALESCE(NULLIF(?,''),niu)
		 WHERE id = ?`,
		req.Prenom, req.Nom, tel, req.Email, req.Adresse, req.Profession, req.Nationalite,
		req.LieuNaissance, req.DateNaissance, strings.TrimSpace(req.Niu), id,
	).Error; err != nil {
		response.Interne(c, err, "modifierClient")
		return
	}

	details := map[string]interface{}{"modifie_par": claims.UtilisateurID}

	// Champs réservés à la Direction Générale. Un chef d'agence qui les
	// enverrait quand même se les voit simplement ignorer.
	if claims.Role == organisation.RoleDirectionGenerale {
		if req.AgenceCode != "" && req.AgenceCode != agenceClient.AgenceCode {
			if !organisation.CodeAgenceValide(req.AgenceCode) {
				response.Invalide(c, "L'agence indiquée n'existe pas", "AGENCE_INVALIDE")
				return
			}
			if err := s.db.Exec(
				`UPDATE auth.utilisateurs SET agence_code = ? WHERE id = ?`, req.AgenceCode, id,
			).Error; err != nil {
				response.Interne(c, err, "modifierClient/agence")
				return
			}
			details["ancienneAgence"] = agenceClient.AgenceCode
			details["nouvelleAgence"] = req.AgenceCode
		}

		if req.CodePin != "" {
			if len(req.CodePin) != 4 || strings.Trim(req.CodePin, "0123456789") != "" {
				response.Invalide(c, "Le code PIN doit contenir exactement 4 chiffres", "PIN_INVALIDE")
				return
			}
			hash, err := bcrypt.GenerateFromPassword([]byte(req.CodePin), 12)
			if err != nil {
				response.Interne(c, err, "modifierClient/bcrypt")
				return
			}
			// Le clair est conservé pour que la DG puisse le redonner au client
			// qui l'a oublié ; l'empreinte reste ce qui authentifie.
			if err := s.db.Exec(
				`UPDATE auth.utilisateurs SET code_pin = ?, code_pin_clair = ? WHERE id = ?`,
				string(hash), req.CodePin, id,
			).Error; err != nil {
				response.Interne(c, err, "modifierClient/pin")
				return
			}
			details["codePinReinitialise"] = true
		}
	}

	eid := id
	audit.Journaliser(s.db, audit.Entree{
		UtilisateurID:    claims.UtilisateurID,
		AgenceCode:       claims.AgenceCode,
		Action:           "client.modifier",
		SchemaCible:      "auth",
		TableCible:       "utilisateurs",
		EnregistrementID: &eid,
		Details:          details,
		IP:               c.ClientIP(),
	})

	// La Direction Générale garde la main sur ce qui touche aux sociétaires :
	// une modification faite en agence lui remonte systématiquement.
	lien := "/clients/" + id.String()
	nom := req.Prenom + " " + req.Nom
	if claims.Role == organisation.RoleDirectionGenerale {
		s.notifierChefsAgence(agenceClient.AgenceCode, "Modification d'un client",
			"La Direction Générale a modifié la fiche de "+nom+".", lien)
	} else {
		s.notifierDGComptes(claims, "Modification d'un client",
			nom+" (agence "+agenceClient.AgenceCode+") a été modifié.", lien)
	}

	response.OK(c, gin.H{"message": "Client mis à jour"})
}

type requeteSuppressionClient struct {
	Motif              string `json:"motif" binding:"required,min=10,max=500"`
	NotifierChefAgence *bool  `json:"notifierChefAgence"`
	NotifierClient     *bool  `json:"notifierClient"`
}

func (s *Serveur) supprimerClient(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	// Seuls les chefs d'agence et la DG peuvent désactiver un client.
	if claims.Role != organisation.RoleDirecteurAgence &&
		claims.Role != organisation.RoleRepresentantDirecteur &&
		claims.Role != organisation.RoleDirectionGenerale {
		response.Erreur(c, 403, "Vous n'êtes pas autorisé à désactiver un client", "NON_AUTORISE")
		return
	}

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteSuppressionClient
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Un motif d'au moins 10 caractères est requis", "MOTIF_REQUIS")
		return
	}

	var cl struct {
		Prenom     string `gorm:"column:prenom"`
		Nom        string `gorm:"column:nom"`
		AgenceCode string `gorm:"column:agence_code"`
	}
	if err := s.db.Raw(
		`SELECT prenom, nom, agence_code FROM auth.utilisateurs WHERE id = ? AND type_acteur = 'client'`, id,
	).Scan(&cl).Error; err != nil || cl.AgenceCode == "" {
		response.Introuvable(c, "Client introuvable")
		return
	}

	// Chef d'agence : ne peut désactiver que les clients de son agence.
	if claims.Role != organisation.RoleDirectionGenerale && cl.AgenceCode != claims.AgenceCode {
		response.Erreur(c, 403, "Ce client appartient à une autre agence", "AGENCE_NON_AUTORISEE")
		return
	}

	// Conformité légale : on désactive l'accès sans effacer les données.
	if err := s.db.Exec(`UPDATE auth.utilisateurs SET actif = false WHERE id = ?`, id).Error; err != nil {
		response.Interne(c, err, "supprimerClient")
		return
	}

	eid := id
	audit.Journaliser(s.db, audit.Entree{
		UtilisateurID:    claims.UtilisateurID,
		AgenceCode:       claims.AgenceCode,
		Action:           "client.desactiver",
		SchemaCible:      "auth",
		TableCible:       "utilisateurs",
		EnregistrementID: &eid,
		Details:          map[string]interface{}{"motif": req.Motif, "desactive_par": claims.UtilisateurID},
	})

	// Notification au client — envoyée sauf si l'appelant a explicitement désactivé.
	if req.NotifierClient == nil || *req.NotifierClient {
		notification.Envoyer(notification.Notification{
			UtilisateurID: id,
			Type:          notification.TypeCompte,
			Titre:         "Votre compte a été fermé",
			Message:       "Suite à une décision de votre agence, votre accès à MyMofi a été désactivé. Contactez votre agence pour plus d'informations.",
		})
	}

	lien := "/clients/" + id.String()

	// Quand c'est la DG qui désactive : notifier les chefs de l'agence si toggle activé.
	if claims.Role == organisation.RoleDirectionGenerale {
		notifier := req.NotifierChefAgence == nil || *req.NotifierChefAgence
		if notifier {
			s.notifierChefsAgence(cl.AgenceCode,
				"Désactivation d'un client",
				"La Direction Générale a désactivé le compte de "+cl.Prenom+" "+cl.Nom+". Motif : "+req.Motif,
				lien)
		}
	} else {
		// Chef d'agence qui désactive : notifier la DG automatiquement.
		s.notifierDGComptes(claims,
			"Désactivation d'un client",
			cl.Prenom+" "+cl.Nom+" (agence "+cl.AgenceCode+") a été désactivé. Motif : "+req.Motif,
			lien)
	}

	response.OK(c, gin.H{"message": "Client désactivé avec succès"})
}

// ─── Réactivation et restriction d'un client ────────────────────────────────

// chargerClientPourDecision vérifie les droits de l'appelant sur un client et
// renvoie son identité. Les trois gestes (réactiver, restreindre, lever)
// partagent exactement le même contrôle : le factoriser évite qu'un oubli sur
// l'un ouvre une porte que les autres ferment.
func (s *Serveur) chargerClientPourDecision(c *gin.Context) (uuid.UUID, *infoClient, bool) {
	claims := jwtauth.ClaimsDe(c)

	if claims.Role != organisation.RoleDirecteurAgence &&
		claims.Role != organisation.RoleRepresentantDirecteur &&
		claims.Role != organisation.RoleDirectionGenerale {
		response.Erreur(c, 403, "Vous n'êtes pas autorisé à effectuer cette action", "NON_AUTORISE")
		return uuid.Nil, nil, false
	}

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return uuid.Nil, nil, false
	}

	var cl infoClient
	if err := s.db.Raw(
		`SELECT prenom, nom, agence_code, actif FROM auth.utilisateurs
		 WHERE id = ? AND type_acteur = 'client'`, id,
	).Scan(&cl).Error; err != nil || cl.AgenceCode == "" {
		response.Introuvable(c, "Client introuvable")
		return uuid.Nil, nil, false
	}

	if claims.Role != organisation.RoleDirectionGenerale && cl.AgenceCode != claims.AgenceCode {
		response.Erreur(c, 403, "Ce client appartient à une autre agence", "AGENCE_NON_AUTORISEE")
		return uuid.Nil, nil, false
	}

	return id, &cl, true
}

type infoClient struct {
	Prenom     string `gorm:"column:prenom"`
	Nom        string `gorm:"column:nom"`
	AgenceCode string `gorm:"column:agence_code"`
	Actif      bool   `gorm:"column:actif"`
}

func (i infoClient) nomComplet() string { return i.Prenom + " " + i.Nom }

type requeteReactivationClient struct {
	Motif    string `json:"motif" binding:"required,min=10,max=500"`
	Notifier *bool  `json:"notifier"`
}

// reactiverClient rouvre l'accès d'un client désactivé.
func (s *Serveur) reactiverClient(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, cl, ok := s.chargerClientPourDecision(c)
	if !ok {
		return
	}

	var req requeteReactivationClient
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Un motif d'au moins 10 caractères est requis", "MOTIF_REQUIS")
		return
	}

	if cl.Actif {
		response.Invalide(c, "Ce client est déjà actif", "DEJA_ACTIF")
		return
	}

	// La réactivation lève aussi la restriction : rouvrir un compte pour le
	// laisser en lecture seule serait une demi-mesure que personne n'a demandée.
	if err := s.db.Exec(
		`UPDATE auth.utilisateurs
		 SET actif = true, lecture_seule_jusqua = NULL, motif_restriction = NULL
		 WHERE id = ?`, id,
	).Error; err != nil {
		response.Interne(c, err, "reactiverClient")
		return
	}

	eid := id
	audit.Journaliser(s.db, audit.Entree{
		UtilisateurID:    claims.UtilisateurID,
		AgenceCode:       claims.AgenceCode,
		Action:           "client.reactiver",
		SchemaCible:      "auth",
		TableCible:       "utilisateurs",
		EnregistrementID: &eid,
		Details:          map[string]interface{}{"motif": req.Motif, "reactive_par": claims.UtilisateurID},
		IP:               c.ClientIP(),
	})

	lien := "/clients/" + id.String()

	if req.Notifier == nil || *req.Notifier {
		notification.Envoyer(notification.Notification{
			UtilisateurID: id,
			Type:          notification.TypeCompte,
			Titre:         "Votre compte a été réactivé",
			Message:       "Votre accès à MyMofi est rétabli. Vous pouvez de nouveau utiliser tous les services.",
		})
	}

	if claims.Role == organisation.RoleDirectionGenerale {
		s.notifierChefsAgence(cl.AgenceCode, "Réactivation d'un client",
			"La Direction Générale a réactivé le compte de "+cl.nomComplet()+". Motif : "+req.Motif, lien)
	} else {
		s.notifierDGComptes(claims, "Réactivation d'un client",
			cl.nomComplet()+" (agence "+cl.AgenceCode+") a été réactivé. Motif : "+req.Motif, lien)
	}

	response.OK(c, gin.H{"message": "Client réactivé avec succès"})
}

type requeteRestrictionClient struct {
	Motif       string `json:"motif" binding:"required,min=10,max=500"`
	DureeHeures int    `json:"dureeHeures" binding:"required,min=1,max=8760"`
	Notifier    *bool  `json:"notifier"`
}

// restreindreClient limite un client aux consultations pour une durée bornée.
//
// Contrairement à la désactivation, le client garde l'accès à son espace et
// voit ses soldes : il ne peut simplement plus effectuer d'opération.
func (s *Serveur) restreindreClient(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, cl, ok := s.chargerClientPourDecision(c)
	if !ok {
		return
	}

	var req requeteRestrictionClient
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c,
			"Un motif d'au moins 10 caractères et une durée en heures sont requis",
			"CHAMPS_INVALIDES")
		return
	}

	if !cl.Actif {
		response.Invalide(c,
			"Ce client est désactivé : réactivez-le avant de poser une restriction",
			"CLIENT_DESACTIVE")
		return
	}

	echeance := time.Now().Add(time.Duration(req.DureeHeures) * time.Hour)

	if err := s.db.Exec(
		`UPDATE auth.utilisateurs SET lecture_seule_jusqua = ?, motif_restriction = ? WHERE id = ?`,
		echeance, req.Motif, id,
	).Error; err != nil {
		response.Interne(c, err, "restreindreClient")
		return
	}

	eid := id
	audit.Journaliser(s.db, audit.Entree{
		UtilisateurID:    claims.UtilisateurID,
		AgenceCode:       claims.AgenceCode,
		Action:           "client.restreindre",
		SchemaCible:      "auth",
		TableCible:       "utilisateurs",
		EnregistrementID: &eid,
		Details: map[string]interface{}{
			"motif": req.Motif, "dureeHeures": req.DureeHeures, "echeance": echeance,
		},
		IP: c.ClientIP(),
	})

	lien := "/clients/" + id.String()
	duree := fmt.Sprintf("%d heure(s)", req.DureeHeures)

	if req.Notifier == nil || *req.Notifier {
		notification.Envoyer(notification.Notification{
			UtilisateurID: id,
			Type:          notification.TypeSecurite,
			Titre:         "Votre compte est bloqué",
			Message: "Vous pouvez consulter vos comptes mais aucune opération n'est possible pendant " +
				duree + ". Motif : " + req.Motif,
		})
	}

	if claims.Role == organisation.RoleDirectionGenerale {
		s.notifierChefsAgence(cl.AgenceCode, "Restriction d'un client",
			"La Direction Générale a placé "+cl.nomComplet()+" en lecture seule pour "+duree+". Motif : "+req.Motif,
			lien)
	} else {
		s.notifierDGComptes(claims, "Restriction d'un client",
			cl.nomComplet()+" (agence "+cl.AgenceCode+") est en lecture seule pour "+duree+". Motif : "+req.Motif,
			lien)
	}

	response.OK(c, gin.H{
		"message":            "Client placé en lecture seule",
		"lectureSeuleJusqua": echeance.Format(time.RFC3339),
	})
}

// leverRestrictionClient rend au client l'usage complet de son compte avant
// l'échéance prévue.
func (s *Serveur) leverRestrictionClient(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, cl, ok := s.chargerClientPourDecision(c)
	if !ok {
		return
	}

	if err := s.db.Exec(
		`UPDATE auth.utilisateurs SET lecture_seule_jusqua = NULL, motif_restriction = NULL WHERE id = ?`, id,
	).Error; err != nil {
		response.Interne(c, err, "leverRestrictionClient")
		return
	}

	eid := id
	audit.Journaliser(s.db, audit.Entree{
		UtilisateurID:    claims.UtilisateurID,
		AgenceCode:       claims.AgenceCode,
		Action:           "client.lever_restriction",
		SchemaCible:      "auth",
		TableCible:       "utilisateurs",
		EnregistrementID: &eid,
		IP:               c.ClientIP(),
	})

	notification.Envoyer(notification.Notification{
		UtilisateurID: id,
		Type:          notification.TypeCompte,
		Titre:         "Restriction levée",
		Message:       "Vous pouvez de nouveau effectuer des opérations sur vos comptes.",
	})

	lien := "/clients/" + id.String()
	if claims.Role == organisation.RoleDirectionGenerale {
		s.notifierChefsAgence(cl.AgenceCode, "Levée de restriction",
			"La Direction Générale a levé la restriction de "+cl.nomComplet()+".", lien)
	} else {
		s.notifierDGComptes(claims, "Levée de restriction",
			"La restriction de "+cl.nomComplet()+" (agence "+cl.AgenceCode+") a été levée.", lien)
	}

	response.OK(c, gin.H{"message": "Restriction levée"})
}

// notifierChefsAgence appelle l'endpoint interne du service Auth pour récupérer
// les IDs des chefs d'agence, puis envoie une notification à chacun.
//
// `lien` mène à la fiche concernée : le destinataire clique et y arrive, au
// lieu d'aller la rechercher.
// notifierPersonnelAgence prévient les agents d'une agence tenant les rôles
// indiqués.
//
// Le guichet doit savoir qu'un dossier l'attend sans avoir à rafraîchir un
// écran : c'est ce qui distingue une file d'attente vivante d'une liste qu'on
// découvre par hasard.
func (s *Serveur) notifierPersonnelAgence(agenceCode string, roles []organisation.Role, titre, message, lien string, typeNotif notification.Type) {
	go func() {
		liste := make([]string, 0, len(roles))
		for _, r := range roles {
			liste = append(liste, string(r))
		}

		url := urlAuth() + "/interne/ids-chefs-agence?agenceCode=" + agenceCode +
			"&role=" + strings.Join(liste, ",")
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			return
		}
		req.Header.Set("X-Interne-Secret", secretInterne())

		client := &http.Client{Timeout: 5 * time.Second}
		rep, err := client.Do(req)
		if err != nil || rep.StatusCode != 200 {
			log.Printf("notif: agency staff lookup failed for %s: %v", agenceCode, err)
			return
		}
		defer rep.Body.Close()

		var body struct {
			IDs []uuid.UUID `json:"ids"`
		}
		if err := json.NewDecoder(rep.Body).Decode(&body); err != nil {
			return
		}

		for _, id := range body.IDs {
			notification.Envoyer(notification.Notification{
				UtilisateurID: id,
				Type:          typeNotif,
				Titre:         titre,
				Message:       message,
				Lien:          lien,
			})
		}
	}()
}

func (s *Serveur) notifierChefsAgence(agenceCode, titre, message, lien string) {
	go func() {
		url := urlAuth() + "/interne/ids-chefs-agence?agenceCode=" + agenceCode
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			return
		}
		req.Header.Set("X-Interne-Secret", secretInterne())

		client := &http.Client{Timeout: 5 * time.Second}
		rep, err := client.Do(req)
		if err != nil || rep.StatusCode != 200 {
			return
		}
		defer rep.Body.Close()

		var body struct {
			IDs []uuid.UUID `json:"ids"`
		}
		if err := json.NewDecoder(rep.Body).Decode(&body); err != nil {
			return
		}

		for _, id := range body.IDs {
			notification.Envoyer(notification.Notification{
				UtilisateurID: id,
				Type:          notification.TypeSecurite,
				Titre:         titre,
				Message:       message,
				Lien:          lien,
			})
		}
	}()
}

// notifierDGComptes notifie tous les membres de la DG.
func (s *Serveur) notifierDGComptes(claims *jwtauth.Claims, titre, message, lien string) {
	go func() {
		url := urlAuth() + "/interne/ids-chefs-agence?role=direction_generale"
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			return
		}
		req.Header.Set("X-Interne-Secret", secretInterne())

		hc := &http.Client{Timeout: 5 * time.Second}
		rep, err := hc.Do(req)
		if err != nil || rep.StatusCode != 200 {
			return
		}
		defer rep.Body.Close()

		var body struct {
			IDs []uuid.UUID `json:"ids"`
		}
		if err := json.NewDecoder(rep.Body).Decode(&body); err != nil {
			return
		}

		for _, id := range body.IDs {
			if id == claims.UtilisateurID {
				continue // ne pas notifier celui qui agit
			}
			notification.Envoyer(notification.Notification{
				UtilisateurID: id,
				Type:          notification.TypeSecurite,
				Titre:         titre,
				Message:       message,
				Lien:          lien,
			})
		}
	}()
}

// nomAgence rend le nom lisible d'une agence, avec repli sur son code : une
// agence nouvellement ouverte et pas encore dans la table partagée ne doit pas
// produire une notification amputée.
func nomAgence(code string) string {
	if a, ok := organisation.AgenceParCode(code); ok {
		return a.Nom
	}
	return code
}

// notifierDirectionGenerale prévient tout le siège, sans exclure personne.
//
// Variante de notifierDGComptes pour les événements qui ne viennent pas d'une
// action de la DG — l'ouverture d'un compte depuis le mobile, par exemple, où
// il n'y a pas d'agent à écarter de la liste.
//
// L'agence est un paramètre obligatoire, et non une mention laissée au bon
// vouloir de l'appelant : la DG suit six agences, un message qui n'en nomme
// aucune l'oblige à ouvrir la fiche pour savoir qui est concerné.
func (s *Serveur) notifierDirectionGenerale(agenceCode, titre, message, lien string) {
	titre = titre + " — " + nomAgence(agenceCode)

	go func() {
		url := urlAuth() + "/interne/ids-chefs-agence?role=direction_generale"
		req, err := http.NewRequest(http.MethodGet, url, nil)
		if err != nil {
			return
		}
		req.Header.Set("X-Interne-Secret", secretInterne())

		hc := &http.Client{Timeout: 5 * time.Second}
		rep, err := hc.Do(req)
		if err != nil || rep.StatusCode != 200 {
			return
		}
		defer rep.Body.Close()

		var body struct {
			IDs []uuid.UUID `json:"ids"`
		}
		if err := json.NewDecoder(rep.Body).Decode(&body); err != nil {
			return
		}

		for _, id := range body.IDs {
			notification.Envoyer(notification.Notification{
				UtilisateurID: id,
				Type:          notification.TypeCompte,
				Titre:         titre,
				Message:       message,
				Lien:          lien,
			})
		}
	}()
}

// prenomNom lit le nom affichable d'un sociétaire dans auth.utilisateurs.
// Renvoie « Un client » plutôt qu'une chaîne vide : une notification sans nom
// serait inutilisable au guichet.
func prenomNom(db *gorm.DB, utilisateurID uuid.UUID) string {
	var ligne struct {
		Prenom string `gorm:"column:prenom"`
		Nom    string `gorm:"column:nom"`
	}
	err := db.Raw(
		`SELECT prenom, nom FROM auth.utilisateurs WHERE id = ?`, utilisateurID,
	).Scan(&ligne).Error
	if err != nil || ligne.Nom == "" {
		return "Un client"
	}
	return strings.TrimSpace(ligne.Prenom + " " + ligne.Nom)
}

func urlAuth() string {
	if v := os.Getenv("AUTH_SERVICE_URL"); v != "" {
		return v
	}
	return "http://localhost:8081"
}

func secretInterne() string {
	if v := os.Getenv("INTERNE_SECRET"); v != "" {
		return v
	}
	return "mymofi-interne-dev"
}

// ─── Consultation interne (autres microservices) ────────────────────────────

// compteInterne sert aux services Transactions, Crédits et Cotisations qui ont
// besoin de lire un compte sans passer par les contrôles d'agence.
func (s *Serveur) compteInterne(c *gin.Context) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var compte CompteBancaire
	if err := s.db.First(&compte, "id = ?", id).Error; err != nil {
		response.Introuvable(c, "Compte introuvable")
		return
	}
	response.OK(c, compte)
}

// ─── Tableau de bord ────────────────────────────────────────────────────────

type donneesTableauBord struct {
	SoldeTotalAgence        int64            `json:"soldeTotalAgence"`
	NombreClients           int64            `json:"nombreClients"`
	TransactionsJour        int64            `json:"transactionsJour"`
	MontantTransactionsJour int64            `json:"montantTransactionsJour"`
	DepotsJour              int64            `json:"depotsJour"`
	RetraitsJour            int64            `json:"retraitsJour"`
	ComptesEnAttente        int64            `json:"comptesEnAttente"`
	CreditsEnAttente        int64            `json:"creditsEnAttente"`
	CollectesEnAttente      int64            `json:"collectesEnAttente"`
	RetraitsEnAttenteDg     int64            `json:"retraitsEnAttenteDg"`
	Evolution               []pointEvolution `json:"evolution"`
	ComparaisonAgences      []encourAgence   `json:"comparaisonAgences"`
	// Espèces détenues dans le coffre, distinctes des dépôts des sociétaires.
	SoldeCoffre          int64            `json:"soldeCoffre"`
	SocietairesActifs    int64            `json:"societairesActifs"`
	EvolutionSocietaires []pointEvolution `json:"evolutionSocietaires"`
	EvolutionActifs      []pointEvolution `json:"evolutionActifs"`
}

type pointEvolution struct {
	Libelle string `json:"libelle"`
	Valeur  int64  `json:"valeur"`
}

type encourAgence struct {
	AgenceCode string `json:"agenceCode"`
	Nom        string `json:"nom"`
	Solde      int64  `json:"solde"`
}

func (s *Serveur) tableauBord(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)
	estReseau := claims.Role == organisation.RoleDirectionGenerale ||
		claims.Role == organisation.RoleComiteCreditGeneral

	d := donneesTableauBord{
		Evolution:          make([]pointEvolution, 0),
		ComparaisonAgences: make([]encourAgence, 0),
	}

	// Nombre de clients
	qClients := s.db.Raw(`SELECT COUNT(*) FROM auth.utilisateurs WHERE type_acteur = 'client'`)
	if !estReseau {
		qClients = s.db.Raw(
			`SELECT COUNT(*) FROM auth.utilisateurs WHERE type_acteur = 'client' AND agence_code = ?`,
			claims.AgenceCode,
		)
	}
	qClients.Scan(&d.NombreClients)

	// Solde total des comptes actifs
	qSolde := s.db.Model(&CompteBancaire{}).Where("statut = ?", CompteActif)
	if !estReseau {
		qSolde = qSolde.Where("agence_code = ?", claims.AgenceCode)
	}
	s.db.Model(&CompteBancaire{}).
		Select("COALESCE(SUM(solde), 0)").
		Where("statut = ?", CompteActif).
		Scopes(func(q *gorm.DB) *gorm.DB {
			if !estReseau {
				return q.Where("agence_code = ?", claims.AgenceCode)
			}
			return q
		}).
		Scan(&d.SoldeTotalAgence)

	// Espèces en coffre : la trésorerie du site, que les dépôts des
	// sociétaires ne reflètent pas. Un encours d'agence qui l'ignorerait
	// afficherait quelques milliers de francs là où le coffre en contient
	// plusieurs millions.
	if estReseau {
		s.db.Raw(`SELECT COALESCE(SUM(solde), 0) FROM transactions.coffres_agence`).
			Scan(&d.SoldeCoffre)
	} else {
		s.db.Raw(`SELECT COALESCE(solde, 0) FROM transactions.coffres_agence WHERE agence_code = ?`,
			claims.AgenceCode).Scan(&d.SoldeCoffre)
	}

	// Comptes en attente de validation (transmis au chef)
	qAttente := s.db.Model(&CompteBancaire{}).Where("statut = ?", CompteTransmisChef)
	if !estReseau {
		qAttente = qAttente.Where("agence_code = ?", claims.AgenceCode)
	}
	qAttente.Count(&d.ComptesEnAttente)

	// Dépôts, retraits et volume du jour. Le canal (guichet, mobile,
	// Mobile Money) n'entre pas dans le filtre : une opération faite depuis
	// le mobile est une opération comme une autre pour ce tableau de bord.
	debutJour := time.Now().Truncate(24 * time.Hour)
	agenceFiltre := ""
	if !estReseau {
		agenceFiltre = claims.AgenceCode
	}

	var depots, retraits struct {
		Nombre  int64
		Montant int64
	}
	s.db.Raw(`
		SELECT COUNT(*) AS nombre, COALESCE(SUM(montant), 0) AS montant
		FROM transactions.transactions
		WHERE type = 'depot' AND statut = 'confirme' AND created_at >= ?
		  AND (? = '' OR agence_code = ?)`,
		debutJour, agenceFiltre, agenceFiltre,
	).Scan(&depots)
	s.db.Raw(`
		SELECT COUNT(*) AS nombre, COALESCE(SUM(montant), 0) AS montant
		FROM transactions.transactions
		WHERE type = 'retrait' AND statut = 'confirme' AND created_at >= ?
		  AND (? = '' OR agence_code = ?)`,
		debutJour, agenceFiltre, agenceFiltre,
	).Scan(&retraits)
	d.DepotsJour = depots.Montant
	d.RetraitsJour = retraits.Montant

	s.db.Raw(`
		SELECT COUNT(*) FROM transactions.transactions
		WHERE statut = 'confirme' AND created_at >= ?
		  AND (? = '' OR agence_code = ?)`,
		debutJour, agenceFiltre, agenceFiltre,
	).Scan(&d.TransactionsJour)
	d.MontantTransactionsJour = depots.Montant - retraits.Montant

	// Retraits en attente de validation DG.
	s.db.Raw(`
		SELECT COUNT(*) FROM transactions.transactions
		WHERE statut = 'en_attente_validation'
		  AND (? = '' OR agence_code = ?)`,
		agenceFiltre, agenceFiltre,
	).Scan(&d.RetraitsEnAttenteDg)

	// Crédits en attente d'une décision de comité.
	s.db.Raw(`
		SELECT COUNT(*) FROM credits.demandes_credit
		WHERE statut IN ('soumise', 'en_analyse', 'en_comite_agence', 'en_comite_general')
		  AND (? = '' OR agence_code = ?)`,
		agenceFiltre, agenceFiltre,
	).Scan(&d.CreditsEnAttente)

	// Collectes journalières pas encore contrôlées en caisse.
	s.db.Raw(`
		SELECT COUNT(*) FROM cotisations.collectes
		WHERE statut = 'collectee'
		  AND (? = '' OR agence_code = ?)`,
		agenceFiltre, agenceFiltre,
	).Scan(&d.CollectesEnAttente)

	// Évolution 7 jours — volume total des opérations confirmées par jour.
	for i := 6; i >= 0; i-- {
		jour := time.Now().AddDate(0, 0, -i)
		debut := time.Date(jour.Year(), jour.Month(), jour.Day(), 0, 0, 0, 0, jour.Location())
		fin := debut.Add(24 * time.Hour)

		var volume int64
		s.db.Raw(`
			SELECT COALESCE(SUM(montant), 0) FROM transactions.transactions
			WHERE statut = 'confirme' AND created_at >= ? AND created_at < ?
			  AND (? = '' OR agence_code = ?)`,
			debut, fin, agenceFiltre, agenceFiltre,
		).Scan(&volume)

		d.Evolution = append(d.Evolution, pointEvolution{
			Libelle: debut.Format("02/01"),
			Valeur:  volume,
		})
	}

	// Sociétaires actifs à l'instant présent — seule valeur qu'on puisse
	// affirmer avec certitude, faute d'avoir observé le compteur dans le
	// passé.
	s.db.Raw(`
		SELECT COUNT(*) FROM auth.utilisateurs
		WHERE type_acteur = 'client' AND actif = true
		  AND (? = '' OR agence_code = ?)`,
		agenceFiltre, agenceFiltre,
	).Scan(&d.SocietairesActifs)

	// Évolution hebdomadaire : nouvelles inscriptions moins désactivations,
	// plus réactivations, sur 8 semaines glissantes. Les (dés)activations
	// viennent du journal d'audit — seule trace fiable de ces événements,
	// puisque la fiche client ne garde qu'un drapeau actif/inactif sans
	// historique. On reconstruit le compteur actif semaine par semaine en
	// partant du total d'aujourd'hui et en retirant la variation de chaque
	// semaine, de la plus récente à la plus ancienne.
	type variationSemaine struct {
		Debut, Fin     time.Time
		Libelle        string
		NouvellesInscr int64
		Desactivations int64
		Reactivations  int64
	}
	semaines := make([]variationSemaine, 8)
	for i := 0; i < 8; i++ {
		fin := time.Now().AddDate(0, 0, -7*i)
		debut := fin.AddDate(0, 0, -7)
		semaines[7-i] = variationSemaine{Debut: debut, Fin: fin, Libelle: debut.Format("02/01")}
	}
	for i := range semaines {
		sem := &semaines[i]
		s.db.Raw(`
			SELECT COUNT(*) FROM auth.utilisateurs
			WHERE type_acteur = 'client' AND created_at >= ? AND created_at < ?
			  AND (? = '' OR agence_code = ?)`,
			sem.Debut, sem.Fin, agenceFiltre, agenceFiltre,
		).Scan(&sem.NouvellesInscr)
		s.db.Raw(`
			SELECT COUNT(*) FROM sync.journal_audit
			WHERE action = 'client.desactiver' AND created_at >= ? AND created_at < ?
			  AND (? = '' OR agence_code = ?)`,
			sem.Debut, sem.Fin, agenceFiltre, agenceFiltre,
		).Scan(&sem.Desactivations)
		s.db.Raw(`
			SELECT COUNT(*) FROM sync.journal_audit
			WHERE action = 'client.reactiver' AND created_at >= ? AND created_at < ?
			  AND (? = '' OR agence_code = ?)`,
			sem.Debut, sem.Fin, agenceFiltre, agenceFiltre,
		).Scan(&sem.Reactivations)
	}

	// Point courant = total actif d'aujourd'hui ; chaque point antérieur se
	// déduit en retirant la variation de la semaine qui l'a suivi.
	d.EvolutionSocietaires = make([]pointEvolution, 8)
	d.EvolutionActifs = make([]pointEvolution, 8)
	actifsCourant := d.SocietairesActifs
	for i := 7; i >= 0; i-- {
		sem := semaines[i]
		variation := sem.NouvellesInscr - sem.Desactivations + sem.Reactivations
		d.EvolutionSocietaires[i] = pointEvolution{Libelle: sem.Libelle, Valeur: variation}
		d.EvolutionActifs[i] = pointEvolution{Libelle: sem.Fin.Format("02/01"), Valeur: actifsCourant}
		actifsCourant -= variation
	}

	// Comparaison entre agences (rôles réseau uniquement)
	if estReseau {
		for _, ag := range organisation.Agences {
			var solde int64
			s.db.Model(&CompteBancaire{}).
				Select("COALESCE(SUM(solde), 0)").
				Where("statut = ? AND agence_code = ?", CompteActif, ag.Code).
				Scan(&solde)
			d.ComparaisonAgences = append(d.ComparaisonAgences, encourAgence{
				AgenceCode: ag.Code,
				Nom:        ag.Nom,
				Solde:      solde,
			})
		}
	}

	response.OK(c, d)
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

func normaliserDateNaissance(v string) (string, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", false
	}
	if date, err := time.Parse("2006-01-02", v); err == nil {
		return date.Format("2006-01-02"), true
	}
	if date, err := time.Parse("02/01/2006", v); err == nil {
		return date.Format("2006-01-02"), true
	}
	// Filet pour les sessions créées avant le fix : GORM *string gorm:"type:date"
	// produisait "2006-01-02 15:04:05 +0000 UTC". On extrait les 10 premiers caractères.
	if len(v) > 10 {
		if date, err := time.Parse("2006-01-02", v[:10]); err == nil {
			return date.Format("2006-01-02"), true
		}
	}
	return "", false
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
