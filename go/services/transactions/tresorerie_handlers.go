package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/moneyland/mymofi/shared/audit"
	"github.com/moneyland/mymofi/shared/jwtauth"
	"github.com/moneyland/mymofi/shared/notification"
	"github.com/moneyland/mymofi/shared/organisation"
	"github.com/moneyland/mymofi/shared/response"
)

// exigerArbitreTresorerie n'autorise que ceux qui arbitrent les fonds du
// réseau : la Direction Générale, et le représentant du directeur en poste au
// siège, qui la supplée en son absence.
//
// Le représentant d'une agence ordinaire en est exclu à dessein : il
// approuverait le réapprovisionnement de sa propre agence, c'est-à-dire sa
// propre demande. Le contrôle perd tout son sens dès que le demandeur peut
// signer.
func exigerArbitreTresorerie() gin.HandlerFunc {
	siege := organisation.Siege().Code

	return func(c *gin.Context) {
		claims := jwtauth.ClaimsDe(c)
		if claims == nil {
			response.Erreur(c, 401, "Authentification requise", "NON_AUTHENTIFIE")
			c.Abort()
			return
		}

		autorise := claims.Role == organisation.RoleDirectionGenerale ||
			(claims.Role == organisation.RoleRepresentantDirecteur && claims.AgenceCode == siege)

		if !autorise {
			response.Erreur(c, 403,
				"Seule la Direction Générale, ou son représentant au siège, peut arbitrer les fonds du réseau",
				"NON_AUTORISE")
			c.Abort()
			return
		}
		c.Next()
	}
}

func urlAuth() string {
	if v := os.Getenv("AUTH_SERVICE_URL"); v != "" {
		return v
	}
	return "http://localhost:8081"
}

func secretInterneTresorerie() string {
	if v := os.Getenv("INTERNE_SECRET"); v != "" {
		return v
	}
	return "mymofi-interne-dev"
}

// idsPersonnel interroge le service Auth pour connaître les destinataires
// d'une notification. Un appel réseau plutôt qu'une lecture directe : le
// schéma auth n'appartient pas à ce service.
func idsPersonnel(agenceCode string, roles ...organisation.Role) []uuid.UUID {
	liste := make([]string, 0, len(roles))
	for _, r := range roles {
		liste = append(liste, string(r))
	}

	url := urlAuth() + "/interne/ids-chefs-agence?role=" + strings.Join(liste, ",")
	if agenceCode != "" {
		url += "&agenceCode=" + agenceCode
	}

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("X-Interne-Secret", secretInterneTresorerie())

	client := &http.Client{Timeout: 5 * time.Second}
	rep, err := client.Do(req)
	if err != nil || rep.StatusCode != 200 {
		log.Printf("tresorerie: staff lookup failed (agence=%q): %v", agenceCode, err)
		return nil
	}
	defer rep.Body.Close()

	var corps struct {
		IDs []uuid.UUID `json:"ids"`
	}
	if err := json.NewDecoder(rep.Body).Decode(&corps); err != nil {
		return nil
	}
	return corps.IDs
}

// notifierTresorerie prévient un ensemble d'agents. L'envoi part en
// arrière-plan : la trésorerie ne doit pas attendre le service Notifications
// pour rendre la main sur une opération d'argent.
func notifierTresorerie(ids []uuid.UUID, titre, message, lien string) {
	for _, id := range ids {
		notification.Envoyer(notification.Notification{
			UtilisateurID: id,
			Titre:         titre,
			Message:       message,
			Type:          notification.TypeInformation,
			Lien:          lien,
		})
	}
}

func notifierSiege(titre, message, lien string) {
	notifierTresorerie(idsPersonnel("", organisation.RoleDirectionGenerale), titre, message, lien)
}

func notifierAgence(agenceCode, titre, message, lien string) {
	notifierTresorerie(idsPersonnel(agenceCode,
		organisation.RoleDirecteurAgence,
		organisation.RoleRepresentantDirecteur,
	), titre, message, lien)
}

// ─── Demandes d'approvisionnement ────────────────────────────────────────────

// ouvrirDemandeAppro crée une demande si aucune n'est déjà en attente pour
// l'agence.
//
// Le garde-fou compte : sans lui, chaque retrait effectué sous le seuil
// créerait une demande de plus, et le siège se retrouverait avec des dizaines
// de lignes pour un seul et même besoin.
func ouvrirDemandeAppro(
	tx *gorm.DB, agenceCode string, montant int64, origine OrigineDemande, motif string,
) (*DemandeApprovisionnement, bool, error) {
	var existante DemandeApprovisionnement
	err := tx.Where("agence_code = ? AND statut = ?", agenceCode, ApproEnAttente).
		First(&existante).Error
	if err == nil {
		// Une demande née d'un simple franchissement de seuil doit pouvoir
		// monter en montant si une opération se retrouve ensuite bloquée.
		if montant > existante.MontantDemande {
			maj := map[string]any{"montant_demande": montant, "origine": origine, "motif": motif}
			if err := tx.Model(&DemandeApprovisionnement{}).
				Where("id = ?", existante.ID).Updates(maj).Error; err != nil {
				return nil, false, err
			}
			existante.MontantDemande = montant
			existante.Origine = origine
			existante.Motif = motif
		}
		return &existante, false, nil
	}
	if err != gorm.ErrRecordNotFound {
		return nil, false, err
	}

	demande := DemandeApprovisionnement{
		AgenceCode:     agenceCode,
		MontantDemande: montant,
		Origine:        origine,
		Motif:          motif,
		Statut:         ApproEnAttente,
	}
	if err := tx.Create(&demande).Error; err != nil {
		return nil, false, err
	}
	return &demande, true, nil
}

// surveillerSeuil ouvre une demande dès que le coffre passe sous son plancher.
//
// Appelée après chaque sortie : c'est le moment où le manque devient réel,
// pas au prochain passage d'un agent sur l'écran de trésorerie.
func surveillerSeuil(tx *gorm.DB, coffre CoffreAgence) {
	if !coffre.SousSeuil() {
		return
	}

	// Ramener le coffre à sa dotation nominale : demander le strict minimum
	// obligerait l'agence à redemander dès l'opération suivante.
	manque := DotationAgence - coffre.Solde
	if manque <= 0 {
		manque = coffre.SeuilAlerte
	}

	_, nouvelle, err := ouvrirDemandeAppro(tx, coffre.AgenceCode, manque, OrigineSeuil,
		"Solde du coffre sous le seuil d'alerte")
	if err != nil {
		log.Printf("tresorerie: seuil watch failed (%s): %v", coffre.AgenceCode, err)
		return
	}
	if !nouvelle {
		return
	}

	nom := nomAgence(coffre.AgenceCode)
	notifierSiege(
		"Agence à court de liquidités",
		nom+" est descendue à "+formaterFcfa(coffre.Solde)+
			" — approvisionnement demandé pour "+formaterFcfa(manque)+".",
		"/tresorerie",
	)
	notifierAgence(coffre.AgenceCode,
		"Coffre sous le seuil d'alerte",
		"Votre coffre est à "+formaterFcfa(coffre.Solde)+
			". Une demande d'approvisionnement est partie au siège.",
		"/tresorerie",
	)
}

func nomAgence(code string) string {
	if a, ok := organisation.AgenceParCode(code); ok {
		return a.Nom
	}
	return code
}

// ─── Consultation ────────────────────────────────────────────────────────────

func (s *Serveur) etatCoffre(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	agence := claims.AgenceCode
	if demande := c.Query("agenceCode"); demande != "" {
		// Seul le siège consulte le coffre d'une autre agence.
		if claims.Role != organisation.RoleDirectionGenerale && demande != claims.AgenceCode {
			response.Erreur(c, 403, "Vous ne pouvez consulter que le coffre de votre agence", "NON_AUTORISE")
			return
		}
		agence = demande
	}

	etat, err := s.construireEtatCoffre(agence)
	if err != nil {
		response.Interne(c, err, "etatCoffre")
		return
	}
	response.OK(c, etat)
}

// listerCoffres donne la vue réseau : réservée au siège, qui arbitre les
// mouvements entre agences.
func (s *Serveur) listerCoffres(c *gin.Context) {
	etats := make([]EtatCoffre, 0, len(organisation.Agences))
	for _, ag := range organisation.Agences {
		etat, err := s.construireEtatCoffre(ag.Code)
		if err != nil {
			continue
		}
		etats = append(etats, etat)
	}
	response.OK(c, etats)
}

func (s *Serveur) construireEtatCoffre(agenceCode string) (EtatCoffre, error) {
	var coffre CoffreAgence
	if err := s.db.First(&coffre, "agence_code = ?", agenceCode).Error; err != nil {
		return EtatCoffre{}, err
	}

	debutJour := time.Now().Truncate(24 * time.Hour)
	var entrees, sorties int64
	s.db.Model(&MouvementCoffre{}).
		Select("COALESCE(SUM(montant), 0)").
		Where("agence_code = ? AND sens = ? AND created_at >= ?", agenceCode, MouvementEntree, debutJour).
		Scan(&entrees)
	s.db.Model(&MouvementCoffre{}).
		Select("COALESCE(SUM(montant), 0)").
		Where("agence_code = ? AND sens = ? AND created_at >= ?", agenceCode, MouvementSortie, debutJour).
		Scan(&sorties)

	var demande *DemandeApprovisionnement
	var trouvee DemandeApprovisionnement
	if err := s.db.Where("agence_code = ? AND statut = ?", agenceCode, ApproEnAttente).
		Order("created_at DESC").First(&trouvee).Error; err == nil {
		demande = &trouvee
	}

	var nbGelees, montantGele int64
	s.db.Model(&Transaction{}).
		Where("agence_code = ? AND statut = ?", agenceCode, TxEnAttenteFonds).
		Count(&nbGelees)
	s.db.Model(&Transaction{}).
		Select("COALESCE(SUM(montant), 0)").
		Where("agence_code = ? AND statut = ?", agenceCode, TxEnAttenteFonds).
		Scan(&montantGele)

	ag, _ := organisation.AgenceParCode(agenceCode)
	return EtatCoffre{
		Coffre:              coffre,
		AgenceNom:           nomAgence(agenceCode),
		EstSiege:            ag.Type == organisation.SiteSiege,
		SousSeuil:           coffre.SousSeuil(),
		EntreesJour:         entrees,
		SortiesJour:         sorties,
		DemandeEnCours:      demande,
		OperationsEnAttente: nbGelees,
		MontantGele:         montantGele,
	}, nil
}

func (s *Serveur) mouvementsCoffre(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	agence := claims.AgenceCode
	if demande := c.Query("agenceCode"); demande != "" {
		if claims.Role != organisation.RoleDirectionGenerale && demande != claims.AgenceCode {
			response.Erreur(c, 403, "Vous ne pouvez consulter que votre agence", "NON_AUTORISE")
			return
		}
		agence = demande
	}

	var mouvements []MouvementCoffre
	if err := s.db.Where("agence_code = ?", agence).
		Order("created_at DESC").Limit(200).Find(&mouvements).Error; err != nil {
		response.Interne(c, err, "mouvementsCoffre")
		return
	}
	response.OK(c, mouvements)
}

func (s *Serveur) listerDemandesAppro(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	q := s.db.Model(&DemandeApprovisionnement{})
	if claims.Role != organisation.RoleDirectionGenerale {
		q = q.Where("agence_code = ?", claims.AgenceCode)
	}
	if statut := c.Query("statut"); statut != "" {
		q = q.Where("statut = ?", statut)
	}

	var demandes []DemandeApprovisionnement
	if err := q.Order("created_at DESC").Limit(200).Find(&demandes).Error; err != nil {
		response.Interne(c, err, "listerDemandesAppro")
		return
	}
	response.OK(c, demandes)
}

// ─── Traitement par le siège ─────────────────────────────────────────────────

type requeteTraitementAppro struct {
	Decision string `json:"decision" binding:"required,oneof=approuver refuser"`
	Montant  int64  `json:"montant"`
	// Agence dans laquelle puiser. Vide : le siège sert sur sa réserve.
	AgenceSource string `json:"agenceSource"`
	Motif        string `json:"motif"`
}

func (s *Serveur) traiterDemandeAppro(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteTraitementAppro
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "La décision doit être « approuver » ou « refuser »", "DECISION_INVALIDE")
		return
	}
	if req.Decision == "refuser" && strings.TrimSpace(req.Motif) == "" {
		response.Invalide(c, "Un motif est obligatoire pour refuser une demande", "MOTIF_REQUIS")
		return
	}

	var demande DemandeApprovisionnement
	if err := s.db.First(&demande, "id = ?", id).Error; err != nil {
		response.Introuvable(c, "Demande introuvable")
		return
	}
	if demande.Statut != ApproEnAttente {
		response.Invalide(c, "Cette demande a déjà été traitée", "DEJA_TRAITEE")
		return
	}

	if req.Decision == "refuser" {
		maintenant := time.Now()
		motif := strings.TrimSpace(req.Motif)
		if err := s.db.Model(&DemandeApprovisionnement{}).Where("id = ?", id).
			Updates(map[string]any{
				"statut":      ApproRefusee,
				"traitee_par": claims.UtilisateurID,
				"traitee_le":  maintenant,
				"motif_refus": motif,
			}).Error; err != nil {
			response.Interne(c, err, "traiterDemandeAppro/refus")
			return
		}
		notifierAgence(demande.AgenceCode, "Approvisionnement refusé",
			"Le siège a refusé votre demande : "+motif, "/tresorerie")
		response.OK(c, gin.H{"statut": ApproRefusee})
		return
	}

	montant := req.Montant
	if montant <= 0 {
		montant = demande.MontantDemande
	}

	source := strings.TrimSpace(req.AgenceSource)
	if source == "" {
		source = organisation.Siege().Code
	}
	if source == demande.AgenceCode {
		response.Invalide(c,
			"L'agence source doit être différente de l'agence approvisionnée", "SOURCE_IDENTIQUE")
		return
	}
	if !organisation.CodeAgenceValide(source) {
		response.Invalide(c, "Agence source inconnue", "AGENCE_INVALIDE")
		return
	}

	err = s.db.Transaction(func(tx *gorm.DB) error {
		coffreSource, err := chargerCoffreVerrouille(tx, source)
		if err != nil {
			return errMetier{404, "Coffre source introuvable", "COFFRE_INTROUVABLE"}
		}
		if coffreSource.Solde < montant {
			return errMetier{400,
				nomAgence(source) + " ne dispose que de " + formaterFcfa(coffreSource.Solde) +
					" : montant trop élevé.",
				"SOURCE_INSUFFISANTE"}
		}

		motif := "Approvisionnement de " + nomAgence(demande.AgenceCode)
		if _, err := bougerCoffre(tx, source, CoffrePrelevement, MouvementSortie,
			montant, motif, nil, claims.UtilisateurID); err != nil {
			return err
		}
		if _, err := bougerCoffre(tx, demande.AgenceCode, CoffreApprovisionnement, MouvementEntree,
			montant, "Approvisionnement depuis "+nomAgence(source), nil, claims.UtilisateurID); err != nil {
			return err
		}

		maintenant := time.Now()
		if err := tx.Model(&DemandeApprovisionnement{}).Where("id = ?", id).
			Updates(map[string]any{
				"statut":          ApproApprouvee,
				"montant_accorde": montant,
				"agence_source":   source,
				"traitee_par":     claims.UtilisateurID,
				"traitee_le":      maintenant,
			}).Error; err != nil {
			return err
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           "approvisionnement_agence",
			SchemaCible:      "transactions",
			TableCible:       "coffres_agence",
			EnregistrementID: &id,
			Details: map[string]any{
				"agence": demande.AgenceCode, "source": source, "montant": montant,
			},
			IP:         c.ClientIP(),
			AgenceCode: claims.AgenceCode,
		})
		return nil
	})
	if err != nil {
		repondreErreur(c, err, "traiterDemandeAppro")
		return
	}

	notifierAgence(demande.AgenceCode, "Coffre approvisionné",
		formaterFcfa(montant)+" viennent d'être versés dans votre coffre depuis "+
			nomAgence(source)+".", "/tresorerie")

	// Les opérations gelées peuvent enfin être servies.
	servies := s.rejouerOperationsGelees(demande.AgenceCode)

	response.OK(c, gin.H{
		"statut":            ApproApprouvee,
		"montant":           montant,
		"agenceSource":      source,
		"operationsServies": servies,
	})
}

type requeteAjustementCoffre struct {
	// Solde réellement constaté lors du comptage physique.
	NouveauSolde int64  `json:"nouveauSolde"`
	Motif        string `json:"motif" binding:"required,min=5"`
}

// ajusterCoffre aligne le solde théorique sur un comptage physique.
//
// L'écart n'est jamais corrigé en silence : il devient une ligne du grand
// livre, avec son motif et son auteur.
func (s *Serveur) ajusterCoffre(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	agence := c.Param("agenceCode")
	if !organisation.CodeAgenceValide(agence) {
		response.Invalide(c, "Agence inconnue", "AGENCE_INVALIDE")
		return
	}

	var req requeteAjustementCoffre
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c,
			"Un nouveau solde et un motif d'au moins 5 caractères sont requis", "CHAMPS_MANQUANTS")
		return
	}
	if req.NouveauSolde < 0 {
		response.Invalide(c, "Le solde ne peut pas être négatif", "MONTANT_INVALIDE")
		return
	}

	var coffreFinal CoffreAgence
	err := s.db.Transaction(func(tx *gorm.DB) error {
		coffre, err := chargerCoffreVerrouille(tx, agence)
		if err != nil {
			return errMetier{404, "Coffre introuvable", "COFFRE_INTROUVABLE"}
		}

		ecart := req.NouveauSolde - coffre.Solde
		if ecart == 0 {
			coffreFinal = coffre
			return nil
		}

		sens := MouvementEntree
		montant := ecart
		if ecart < 0 {
			sens = MouvementSortie
			montant = -ecart
		}

		coffreFinal, err = bougerCoffre(tx, agence, CoffreAjustement, sens, montant,
			strings.TrimSpace(req.Motif), nil, claims.UtilisateurID)
		if err != nil {
			return err
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID: claims.UtilisateurID,
			Action:        "ajustement_coffre",
			SchemaCible:   "transactions",
			TableCible:    "coffres_agence",
			Details: map[string]any{
				"agence": agence, "ecart": ecart, "motif": req.Motif,
			},
			IP:         c.ClientIP(),
			AgenceCode: claims.AgenceCode,
		})
		return nil
	})
	if err != nil {
		repondreErreur(c, err, "ajusterCoffre")
		return
	}

	notifierAgence(agence, "Coffre ajusté",
		"Le siège a ajusté votre coffre à "+formaterFcfa(coffreFinal.Solde)+
			" — motif : "+req.Motif, "/tresorerie")

	response.OK(c, coffreFinal)
}
