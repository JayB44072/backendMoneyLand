package main

import (
	"fmt"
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

// Règlement des modalités d'adhésion.
//
// Le sociétaire ne paie qu'une fois son dossier approuvé. Ce choix règle un
// problème que l'ordre inverse rendait insoluble : encaisser avant la décision
// obligeait, en cas de rejet, à rembourser quelqu'un qui n'a pas de compte —
// donc en espèces au guichet, sans trace bancaire, sur un dossier justement
// jugé douteux.
//
// Ici, l'argent n'entre qu'au moment où il devient un compte.

type requetePaiement struct {
	// Référence de l'encaissement : reçu de caisse ou transaction Mobile Money.
	// Obligatoire — un règlement sans pièce justificative n'est pas contrôlable
	// lors de l'arrêté de caisse.
	Reference string `json:"reference" binding:"required"`
	Montant   int64  `json:"montant"`
}

// enregistrerPaiement encaisse les modalités et active le compte.
func (s *Serveur) enregistrerPaiement(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requetePaiement
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c,
			"La référence du règlement est obligatoire (reçu de caisse ou Mobile Money)",
			"REFERENCE_REQUISE")
		return
	}

	var compte CompteBancaire
	if err := s.db.First(&compte, "id = ?", id).Error; err != nil {
		response.Introuvable(c, "Dossier introuvable")
		return
	}

	// Un client règle son propre dossier ; le personnel encaisse au guichet
	// pour un sociétaire de son agence.
	if claims.Role == organisation.RoleClient {
		if compte.UtilisateurID != claims.UtilisateurID {
			response.Erreur(c, 403, "Ce dossier ne vous appartient pas", "NON_AUTORISE")
			return
		}
	} else if claims.Role != organisation.RoleDirectionGenerale &&
		compte.AgenceCode != claims.AgenceCode {
		response.Erreur(c, 403, "Ce dossier appartient à une autre agence", "AGENCE_NON_AUTORISEE")
		return
	}

	if compte.Statut != CompteAttentePaiement {
		switch compte.Statut {
		case CompteActif:
			response.Invalide(c, "Ce compte est déjà actif et réglé", "DEJA_PAYE")
		case CompteEnAttente, CompteTransmisChef:
			response.Invalide(c,
				"Ce dossier n'est pas encore approuvé. Le règlement n'est exigible qu'après la décision du chef d'agence.",
				"PAS_ENCORE_APPROUVE")
		case CompteExpire:
			response.Invalide(c,
				"Le délai de règlement est dépassé. Le dossier doit être repris depuis l'agence.",
				"DELAI_DEPASSE")
		default:
			response.Invalide(c, "Ce dossier ne peut plus être réglé", "STATUT_INVALIDE")
		}
		return
	}

	// L'échéance est comparée à l'horloge de PostgreSQL plus bas ; ici on ne
	// fait qu'un premier tri lisible pour l'appelant.
	if compte.PaiementAvant != nil && compte.PaiementAvant.Before(time.Now()) {
		response.Invalide(c,
			"Le délai de règlement de 48 heures est dépassé. Rapprochez-vous de votre agence.",
			"DELAI_DEPASSE")
		return
	}

	if req.Montant > 0 && req.Montant < compte.MontantAPayer {
		response.Invalide(c,
			"Règlement incomplet : "+formaterFcfa(compte.MontantAPayer)+" sont attendus",
			"MONTANT_INSUFFISANT")
		return
	}

	conditions := organisation.Conditions[compte.Type]
	maintenant := time.Now()
	reference := strings.TrimSpace(req.Reference)

	err = s.db.Transaction(func(tx *gorm.DB) error {
		// Le solde crédité est le versement moins les frais d'adhésion : part
		// sociale et fonds de solidarité sont ventilés par le service
		// Cotisations, ils n'appartiennent pas au solde du compte.
		solde := compte.MontantAPayer - conditions.MontantTotal
		if solde < 0 {
			solde = 0
		}

		// La condition sur le statut est répétée dans le UPDATE : deux guichets
		// qui encaissent en même temps ne doivent créditer qu'une fois.
		res := tx.Model(&CompteBancaire{}).
			Where("id = ? AND statut = ?", id, CompteAttentePaiement).
			Updates(map[string]any{
				"statut":             CompteActif,
				"solde":              solde,
				"paye_le":            maintenant,
				"reference_paiement": reference,
			})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("DEJA_TRAITE")
		}

		compte.Statut = CompteActif
		compte.Solde = solde
		compte.PayeLe = &maintenant
		compte.ReferencePaiement = &reference

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           "compte.paiement",
			SchemaCible:      "comptes",
			TableCible:       "comptes_bancaires",
			EnregistrementID: &compte.ID,
			Details: map[string]any{
				"numeroCompte": compte.NumeroCompte,
				"montant":      compte.MontantAPayer,
				"reference":    reference,
			},
			IP:         c.ClientIP(),
			AgenceCode: compte.AgenceCode,
		})

		return audit.AFileDattente(tx, compte.AgenceCode, "comptes", "comptes_bancaires",
			audit.OpUpdate, compte.ID, compte)
	})
	if err != nil {
		if err.Error() == "DEJA_TRAITE" {
			response.Invalide(c, "Ce règlement a déjà été enregistré", "DEJA_PAYE")
			return
		}
		response.Interne(c, err, "enregistrerPaiement")
		return
	}

	notification.Envoyer(notification.Notification{
		UtilisateurID: compte.UtilisateurID,
		Titre:         "Compte activé",
		Message: "Votre règlement est enregistré. Le compte " + compte.NumeroCompte +
			" est maintenant actif. Bienvenue chez MoneyLand Finances.",
		Type:    notification.TypeCompte,
		CibleID: &compte.ID,
		Lien:    "/comptes",
	})

	s.notifierDirectionGenerale(
		compte.AgenceCode,
		"Compte activé après règlement",
		compte.NumeroCompte+" — "+formaterFcfa(compte.MontantAPayer)+" encaissés.",
		"/comptes",
	)

	response.OK(c, compte)
}

// ─── Annulation d'une validation ────────────────────────────────────────────

type requeteAnnulation struct {
	Motif string `json:"motif" binding:"required"`
}

// annulerValidation retire une approbation tant que le compte n'est pas réglé.
//
// Le chef d'agence ou la Direction Générale peuvent revenir sur leur décision :
// une pièce se révèle fausse, un doute apparaît. Tant qu'aucun argent n'est
// entré, l'annulation est sans conséquence financière — c'est précisément
// l'intérêt de ne percevoir qu'après validation.
func (s *Serveur) annulerValidation(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteAnnulation
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Motif) == "" {
		response.Invalide(c,
			"Un motif est obligatoire pour annuler une validation",
			"MOTIF_REQUIS")
		return
	}

	var compte CompteBancaire
	if err := s.db.First(&compte, "id = ?", id).Error; err != nil {
		response.Introuvable(c, "Dossier introuvable")
		return
	}

	if claims.Role != organisation.RoleDirectionGenerale && compte.AgenceCode != claims.AgenceCode {
		response.Erreur(c, 403, "Ce dossier appartient à une autre agence", "AGENCE_NON_AUTORISEE")
		return
	}

	// Un compte déjà réglé ne s'annule pas : il faudrait rembourser. On passe
	// alors par la suspension ou la fermeture, qui laissent une trace comptable.
	if compte.Statut != CompteAttentePaiement {
		if compte.Statut == CompteActif {
			response.Invalide(c,
				"Ce compte est déjà réglé et actif. Utilisez la suspension plutôt que l'annulation.",
				"DEJA_PAYE")
			return
		}
		response.Invalide(c, "Ce dossier n'est pas en attente de règlement", "STATUT_INVALIDE")
		return
	}

	motif := strings.TrimSpace(req.Motif)
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&CompteBancaire{}).Where("id = ?", id).Updates(map[string]any{
			"statut":         CompteRefuse,
			"motif_refus":    motif,
			"paiement_avant": nil,
		}).Error; err != nil {
			return err
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           "compte.annulation_validation",
			SchemaCible:      "comptes",
			TableCible:       "comptes_bancaires",
			EnregistrementID: &compte.ID,
			Details:          map[string]any{"motif": motif, "numeroCompte": compte.NumeroCompte},
			IP:               c.ClientIP(),
			AgenceCode:       compte.AgenceCode,
		})
		return nil
	})
	if err != nil {
		response.Interne(c, err, "annulerValidation")
		return
	}

	notification.Envoyer(notification.Notification{
		UtilisateurID: compte.UtilisateurID,
		Titre:         "Validation annulée",
		Message: "L'approbation de votre demande a été annulée : " + motif +
			". Aucun règlement ne vous est demandé. Rapprochez-vous de votre agence.",
		Type:    notification.TypeCompte,
		CibleID: &compte.ID,
	})

	s.notifierDirectionGenerale(
		compte.AgenceCode,
		"Validation annulée",
		compte.NumeroCompte+" — "+motif,
		"/comptes",
	)

	compte.Statut = CompteRefuse
	response.OK(c, compte)
}

// expirerDossiersNonRegles fait tomber les dossiers dont le délai est passé.
//
// Passé l'échéance, le numéro de compte réservé est libéré et la file du
// guichet ne garde pas des dossiers que personne ne viendra régler. Le
// sociétaire est prévenu et peut déposer une nouvelle demande.
func (s *Serveur) expirerDossiersNonRegles() {
	var expires []CompteBancaire
	if err := s.db.Where("statut = ? AND paiement_avant < NOW()", CompteAttentePaiement).
		Find(&expires).Error; err != nil {
		return
	}
	if len(expires) == 0 {
		return
	}

	ids := make([]uuid.UUID, 0, len(expires))
	for _, c := range expires {
		ids = append(ids, c.ID)
	}

	// L'échéance est réévaluée par PostgreSQL dans le UPDATE : l'horloge d'un
	// poste d'agence peut dériver, celle de la base fait foi.
	if err := s.db.Model(&CompteBancaire{}).
		Where("id IN (?) AND statut = ? AND paiement_avant < NOW()", ids, CompteAttentePaiement).
		Update("statut", CompteExpire).Error; err != nil {
		return
	}

	for _, compte := range expires {
		cible := compte.ID
		notification.Envoyer(notification.Notification{
			UtilisateurID: compte.UtilisateurID,
			Titre:         "Délai de règlement dépassé",
			Message: "Faute de règlement dans les 48 heures, votre demande d'ouverture " +
				"a été annulée. Vous pouvez en déposer une nouvelle à tout moment.",
			Type:    notification.TypeCompte,
			CibleID: &cible,
		})
	}
}
