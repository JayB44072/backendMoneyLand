package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/moneyland/mymofi/shared/audit"
	"github.com/moneyland/mymofi/shared/jwtauth"
	"github.com/moneyland/mymofi/shared/notification"
	"github.com/moneyland/mymofi/shared/organisation"
	"github.com/moneyland/mymofi/shared/response"
)

type Serveur struct {
	db *gorm.DB
}

// seuilRetraitDG lit le seuil piloté par la DG, avec repli sur la constante.
func (s *Serveur) seuilRetraitDG() int64 {
	var cfg ConfigLecture
	if err := s.db.First(&cfg, "cle = ?", "seuil_validation_retrait_dg").Error; err != nil {
		return organisation.SeuilRetraitValidationDGDefaut
	}
	v, err := strconv.ParseInt(strings.TrimSpace(cfg.Valeur), 10, 64)
	if err != nil {
		return organisation.SeuilRetraitValidationDGDefaut
	}
	return v
}

// prochaineReference produit TXN-BSA-20260731-0001.
// Le code agence garantit l'unicité même quand plusieurs agences travaillent
// hors ligne simultanément.
func prochaineReference(tx *gorm.DB, agenceCode string) (string, error) {
	jour := time.Now().Format("20060102")
	prefixe := fmt.Sprintf("TXN-%s-%s-", agenceCode, jour)

	var compte int64
	if err := tx.Model(&Transaction{}).Where("reference LIKE ?", prefixe+"%").Count(&compte).Error; err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%04d", prefixe, compte+1), nil
}

// chargerCompteVerrouille lit le compte avec SELECT ... FOR UPDATE.
//
// Sans ce verrou, deux retraits simultanés sur le même compte liraient le même
// solde et pourraient le faire passer en négatif. C'est le point le plus
// sensible de tout le système.
func chargerCompteVerrouille(tx *gorm.DB, compteID uuid.UUID) (CompteLecture, error) {
	var compte CompteLecture
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		First(&compte, "id = ?", compteID).Error
	return compte, err
}

// refuserSiClientRestreint bloque toute opération sur le compte d'un client
// placé en lecture seule ou désactivé par son agence.
//
// Le contrôle porte sur le titulaire, pas sur l'agent au guichet : une
// restriction posée sur un client doit tenir quel que soit le canal emprunté
// pour la contourner. L'échéance est comparée en base afin que l'horloge de
// référence reste celle de PostgreSQL.
func refuserSiClientRestreint(tx *gorm.DB, utilisateurID uuid.UUID) error {
	var etat struct {
		Actif            bool    `gorm:"column:actif"`
		EnLectureSeule   bool    `gorm:"column:en_lecture_seule"`
		MotifRestriction *string `gorm:"column:motif_restriction"`
	}
	err := tx.Raw(`
		SELECT actif,
		       (lecture_seule_jusqua IS NOT NULL AND lecture_seule_jusqua > NOW()) AS en_lecture_seule,
		       motif_restriction
		FROM auth.utilisateurs WHERE id = ?`, utilisateurID).Scan(&etat).Error
	if err != nil {
		return err
	}

	if !etat.Actif {
		return errMetier{403,
			"Le compte de ce client est désactivé : aucune opération n'est possible",
			"CLIENT_DESACTIVE"}
	}
	if etat.EnLectureSeule {
		message := "Ce client est en lecture seule : aucune opération n'est possible"
		if etat.MotifRestriction != nil && *etat.MotifRestriction != "" {
			message += ". Motif : " + *etat.MotifRestriction
		}
		return errMetier{403, message, "CLIENT_RESTREINT"}
	}
	return nil
}

func majSolde(tx *gorm.DB, compteID uuid.UUID, nouveauSolde int64) error {
	return tx.Model(&CompteLecture{}).
		Where("id = ?", compteID).
		Update("solde", nouveauSolde).Error
}

// ─── Dépôt ──────────────────────────────────────────────────────────────────

type requeteDepot struct {
	CompteID    string `json:"compteId" binding:"required"`
	Montant     int64  `json:"montant" binding:"required,gt=0"`
	Description string `json:"description"`
	// Renseignés quand l'argent transite par Mobile Money. Conservés tels
	// quels : c'est la seule trace permettant de rapprocher l'opération de
	// celle de l'opérateur en cas de contestation.
	OperateurMobile  string `json:"operateurMobile"`
	Telephone        string `json:"telephone"`
	ReferenceExterne string `json:"referenceExterne"`
}

func (s *Serveur) depot(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	var req requeteDepot
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Le compte et un montant supérieur à zéro sont requis", "CHAMPS_MANQUANTS")
		return
	}

	compteID, err := uuid.Parse(req.CompteID)
	if err != nil {
		response.Invalide(c, "Identifiant de compte invalide", "ID_INVALIDE")
		return
	}

	var transaction Transaction
	err = s.db.Transaction(func(tx *gorm.DB) error {
		compte, err := chargerCompteVerrouille(tx, compteID)
		if err != nil {
			return errMetier{404, "Compte introuvable", "COMPTE_INTROUVABLE"}
		}
		if compte.Statut != "actif" {
			return errMetier{400, "Ce compte n'est pas actif : aucune opération n'est possible", "COMPTE_INACTIF"}
		}
		if claims.Role == organisation.RoleClient {
			// Le client dépose sur son propre compte, jamais sur celui d'un tiers.
			if compte.UtilisateurID != claims.UtilisateurID {
				return errMetier{403, "Vous ne pouvez déposer que sur votre propre compte", "NON_AUTORISE"}
			}
		} else if claims.Role != organisation.RoleDirectionGenerale && compte.AgenceCode != claims.AgenceCode {
			return errMetier{403, "Ce compte appartient à une autre agence", "AGENCE_NON_AUTORISEE"}
		}
		if err := refuserSiClientRestreint(tx, compte.UtilisateurID); err != nil {
			return err
		}

		// Une caissière encaisse depuis sa caisse : sans session ouverte,
		// l'opération n'appartiendrait à aucun arrêté et échapperait au
		// contrôle de fin de journée.
		session, err := sessionCaisseRequise(tx, claims)
		if err != nil {
			return err
		}

		reference, err := prochaineReference(tx, claims.AgenceCode)
		if err != nil {
			return err
		}

		canal := CanalGuichet
		if claims.Role == organisation.RoleClient {
			canal = CanalMobileMoney
		}
		nouveauSolde := compte.Solde + req.Montant
		transaction = Transaction{
			Reference:        reference,
			CompteID:         compteID,
			Type:             TxDepot,
			Canal:            canal,
			Statut:           TxConfirme,
			Montant:          req.Montant,
			SoldeAvant:       compte.Solde,
			SoldeApres:       nouveauSolde,
			Description:      optionnel(req.Description),
			OperateurMobile:  optionnel(req.OperateurMobile),
			TelephoneMobile:  optionnel(req.Telephone),
			ReferenceExterne: optionnel(req.ReferenceExterne),
			AgenceCode:       claims.AgenceCode,
			EffectuePar:      claims.UtilisateurID,
		}
		if session != nil {
			transaction.SessionCaisseID = &session.ID
		}

		if err := tx.Create(&transaction).Error; err != nil {
			return err
		}
		if err := majSolde(tx, compteID, nouveauSolde); err != nil {
			return err
		}
		// Les espèces entrent dans la caisse et dans le coffre de l'agence.
		if err := crediterCaisse(tx, session, req.Montant); err != nil {
			return err
		}
		if _, err := bougerCoffre(tx, claims.AgenceCode, CoffreDepot, MouvementEntree,
			req.Montant, "Dépôt "+reference, &transaction.ID, claims.UtilisateurID); err != nil {
			return err
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           audit.ActionDepot,
			SchemaCible:      "transactions",
			TableCible:       "transactions",
			EnregistrementID: &transaction.ID,
			Details:          map[string]any{"reference": reference, "montant": req.Montant},
			IP:               c.ClientIP(),
			AgenceCode:       claims.AgenceCode,
		})

		return audit.AFileDattente(tx, claims.AgenceCode, "transactions", "transactions",
			audit.OpInsert, transaction.ID, transaction)
	})
	if err != nil {
		repondreErreur(c, err, "depot")
		return
	}

	// Ces espèces renflouent le coffre : une opération gelée faute de
	// liquidités peut peut-être repartir maintenant. Attendre l'approvisionnement
	// du siège alors que l'argent vient d'entrer ferait patienter un client
	// pour rien. Hors transaction, une fois le dépôt bien enregistré.
	s.rejouerOperationsGelees(claims.AgenceCode)

	response.Cree(c, transaction)
}

// ─── Retrait ────────────────────────────────────────────────────────────────

type requeteRetrait struct {
	CompteID    string `json:"compteId" binding:"required"`
	Montant     int64  `json:"montant" binding:"required,gt=0"`
	Description string `json:"description"`
	// Voir requeteDepot : mêmes informations Mobile Money, même raison.
	OperateurMobile  string `json:"operateurMobile"`
	Telephone        string `json:"telephone"`
	ReferenceExterne string `json:"referenceExterne"`
}

func (s *Serveur) retrait(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	var req requeteRetrait
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Le compte et un montant supérieur à zéro sont requis", "CHAMPS_MANQUANTS")
		return
	}

	compteID, err := uuid.Parse(req.CompteID)
	if err != nil {
		response.Invalide(c, "Identifiant de compte invalide", "ID_INVALIDE")
		return
	}

	seuil := s.seuilRetraitDG()
	attenteValidation := req.Montant > seuil

	// Renseignés dans la transaction, exploités après le commit : les
	// notifications ne doivent partir que si l'écriture a réellement abouti.
	var coffreGele bool
	var manqueGele int64

	var transaction Transaction
	err = s.db.Transaction(func(tx *gorm.DB) error {
		compte, err := chargerCompteVerrouille(tx, compteID)
		if err != nil {
			return errMetier{404, "Compte introuvable", "COMPTE_INTROUVABLE"}
		}
		if compte.Statut != "actif" {
			return errMetier{400, "Ce compte n'est pas actif : aucune opération n'est possible", "COMPTE_INACTIF"}
		}
		if claims.Role == organisation.RoleClient {
			if compte.UtilisateurID != claims.UtilisateurID {
				return errMetier{403, "Vous ne pouvez retirer que depuis votre propre compte", "NON_AUTORISE"}
			}
		} else if claims.Role != organisation.RoleDirectionGenerale && compte.AgenceCode != claims.AgenceCode {
			return errMetier{403, "Ce compte appartient à une autre agence", "AGENCE_NON_AUTORISEE"}
		}
		if err := refuserSiClientRestreint(tx, compte.UtilisateurID); err != nil {
			return err
		}

		disponible := compte.SoldeDisponible()
		if req.Montant > disponible {
			cond := organisation.Conditions[compte.Type]
			return errMetier{400,
				"Solde insuffisant. Ce compte doit conserver au minimum " +
					formaterFcfa(cond.MinimumEnCompte) + ". Retrait maximum possible : " +
					formaterFcfa(disponible) + ".",
				"SOLDE_INSUFFISANT"}
		}

		session, err := sessionCaisseRequise(tx, claims)
		if err != nil {
			return err
		}

		reference, err := prochaineReference(tx, claims.AgenceCode)
		if err != nil {
			return err
		}

		canal := CanalGuichet
		if claims.Role == organisation.RoleClient {
			canal = CanalMobileMoney
		}
		transaction = Transaction{
			Reference:           reference,
			CompteID:            compteID,
			Type:                TxRetrait,
			Canal:               canal,
			Montant:             req.Montant,
			SoldeAvant:          compte.Solde,
			Description:         optionnel(req.Description),
			OperateurMobile:     optionnel(req.OperateurMobile),
			TelephoneMobile:     optionnel(req.Telephone),
			ReferenceExterne:    optionnel(req.ReferenceExterne),
			NecessiteValidation: attenteValidation,
			AgenceCode:          claims.AgenceCode,
			EffectuePar:         claims.UtilisateurID,
		}
		if session != nil {
			transaction.SessionCaisseID = &session.ID
		}

		if attenteValidation {
			// Le solde n'est PAS débité tant que la DG n'a pas tranché : le
			// client ne doit pas voir son argent disparaître d'un compte pour
			// une opération qui peut être refusée.
			transaction.Statut = TxEnAttenteValidation
			transaction.SoldeApres = compte.Solde
			if err := tx.Create(&transaction).Error; err != nil {
				return err
			}
		} else {
			// Le coffre de l'agence doit pouvoir servir les billets. S'il ne
			// le peut pas, on ne refuse pas le client : l'opération est gelée,
			// le siège est sollicité, et elle repartira toute seule dès
			// l'approvisionnement.
			coffre, err := chargerCoffreVerrouille(tx, claims.AgenceCode)
			if err != nil {
				return err
			}

			if coffre.Solde < req.Montant {
				transaction.Statut = TxEnAttenteFonds
				transaction.SoldeApres = compte.Solde
				if err := tx.Create(&transaction).Error; err != nil {
					return err
				}

				manque := req.Montant - coffre.Solde
				if _, _, err := ouvrirDemandeAppro(tx, claims.AgenceCode,
					manque+DotationAgence, OrigineOperation,
					"Retrait de "+formaterFcfa(req.Montant)+" en attente de liquidités"); err != nil {
					return err
				}
				coffreGele = true
				manqueGele = manque
			} else {
				nouveauSolde := compte.Solde - req.Montant
				transaction.Statut = TxConfirme
				transaction.SoldeApres = nouveauSolde
				if err := tx.Create(&transaction).Error; err != nil {
					return err
				}
				if err := majSolde(tx, compteID, nouveauSolde); err != nil {
					return err
				}
				// Les espèces quittent la caisse et le coffre. Un retrait en
				// attente de validation DG ne les touche pas encore :
				// l'argent est toujours là.
				if err := debiterCaisse(tx, session, req.Montant); err != nil {
					return err
				}
				restant, err := bougerCoffre(tx, claims.AgenceCode, CoffreRetrait, MouvementSortie,
					req.Montant, "Retrait "+reference, &transaction.ID, claims.UtilisateurID)
				if err != nil {
					return err
				}
				surveillerSeuil(tx, restant)
			}
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           audit.ActionRetrait,
			SchemaCible:      "transactions",
			TableCible:       "transactions",
			EnregistrementID: &transaction.ID,
			Details: map[string]any{
				"reference": reference, "montant": req.Montant,
				"enAttenteValidationDG": attenteValidation,
			},
			IP:         c.ClientIP(),
			AgenceCode: claims.AgenceCode,
		})

		return audit.AFileDattente(tx, claims.AgenceCode, "transactions", "transactions",
			audit.OpInsert, transaction.ID, transaction)
	})
	if err != nil {
		repondreErreur(c, err, "retrait")
		return
	}

	if coffreGele {
		nom := nomAgence(claims.AgenceCode)
		notifierSiege("Retrait bloqué faute de liquidités",
			nom+" ne peut pas servir un retrait de "+formaterFcfa(transaction.Montant)+
				" — il manque "+formaterFcfa(manqueGele)+".", "/tresorerie")
		notifierAgence(claims.AgenceCode, "Retrait en attente de fonds",
			"Un retrait de "+formaterFcfa(transaction.Montant)+
				" attend un approvisionnement du siège.", "/tresorerie")

		// Le client apprend que sa demande suit son cours, sans qu'on lui
		// dise que l'agence manque d'espèces : l'état de la trésorerie est
		// une information interne, et l'annoncer entretiendrait une
		// inquiétude sur la solidité de l'établissement.
		var titulaire CompteLecture
		if err := s.db.First(&titulaire, "id = ?", transaction.CompteID).Error; err == nil {
			notification.Envoyer(notification.Notification{
				UtilisateurID: titulaire.UtilisateurID,
				Titre:         "Demande de retrait en attente",
				Message: "Votre demande de retrait de " + formaterFcfa(transaction.Montant) +
					" est en cours de traitement. Votre compte n'a pas été débité : " +
					"vous serez prévenu dès qu'elle sera finalisée.",
				Type:    notification.TypeTransaction,
				CibleID: &transaction.ID,
			})
		}
	}

	// Un retrait au-delà du seuil ne part pas tout seul : la Direction
	// Générale doit le voir arriver pour pouvoir trancher, sans avoir à
	// surveiller l'écran de validation en permanence.
	if attenteValidation {
		notifierSiege("Retrait à valider",
			nomAgence(claims.AgenceCode)+" a saisi un retrait de "+
				formaterFcfa(transaction.Montant)+", au-delà du seuil de "+
				formaterFcfa(seuil)+". Votre validation est attendue.",
			"/transactions/validation")
	}

	response.Cree(c, transaction)
}

// ─── Virement ───────────────────────────────────────────────────────────────

type requeteVirement struct {
	CompteSourceID      string `json:"compteSourceId" binding:"required"`
	CompteDestinationID string `json:"compteDestinationId" binding:"required"`
	Montant             int64  `json:"montant" binding:"required,gt=0"`
	Description         string `json:"description"`
}

func (s *Serveur) virement(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	var req requeteVirement
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Les deux comptes et un montant supérieur à zéro sont requis", "CHAMPS_MANQUANTS")
		return
	}

	sourceID, err := uuid.Parse(req.CompteSourceID)
	if err != nil {
		response.Invalide(c, "Identifiant du compte source invalide", "ID_INVALIDE")
		return
	}
	destID, err := uuid.Parse(req.CompteDestinationID)
	if err != nil {
		response.Invalide(c, "Identifiant du compte destinataire invalide", "ID_INVALIDE")
		return
	}
	if sourceID == destID {
		response.Invalide(c, "Le compte source et le compte destinataire doivent être différents", "COMPTES_IDENTIQUES")
		return
	}

	var txEnvoi Transaction
	err = s.db.Transaction(func(tx *gorm.DB) error {
		// Verrouillage dans un ordre déterministe (UUID croissant) : deux
		// virements croisés A→B et B→A ne peuvent pas se bloquer mutuellement.
		premier, second := sourceID, destID
		if premier.String() > second.String() {
			premier, second = second, premier
		}
		if _, err := chargerCompteVerrouille(tx, premier); err != nil {
			return errMetier{404, "Compte introuvable", "COMPTE_INTROUVABLE"}
		}
		if _, err := chargerCompteVerrouille(tx, second); err != nil {
			return errMetier{404, "Compte introuvable", "COMPTE_INTROUVABLE"}
		}

		var source, destination CompteLecture
		if err := tx.First(&source, "id = ?", sourceID).Error; err != nil {
			return errMetier{404, "Compte source introuvable", "COMPTE_INTROUVABLE"}
		}
		if err := tx.First(&destination, "id = ?", destID).Error; err != nil {
			return errMetier{404, "Compte destinataire introuvable", "COMPTE_INTROUVABLE"}
		}

		if source.Statut != "actif" {
			return errMetier{400, "Le compte source n'est pas actif", "COMPTE_INACTIF"}
		}
		if destination.Statut != "actif" {
			return errMetier{400, "Le compte destinataire n'est pas actif", "COMPTE_INACTIF"}
		}
		if claims.Role == organisation.RoleClient {
			if source.UtilisateurID != claims.UtilisateurID {
				return errMetier{403, "Vous ne pouvez virer que depuis votre propre compte", "NON_AUTORISE"}
			}
		} else if claims.Role != organisation.RoleDirectionGenerale && source.AgenceCode != claims.AgenceCode {
			return errMetier{403, "Le compte source appartient à une autre agence", "AGENCE_NON_AUTORISEE"}
		}
		// Les deux titulaires sont contrôlés : un client restreint ne doit ni
		// envoyer, ni servir de destination pour contourner sa restriction.
		if err := refuserSiClientRestreint(tx, source.UtilisateurID); err != nil {
			return err
		}
		if err := refuserSiClientRestreint(tx, destination.UtilisateurID); err != nil {
			return err
		}

		disponible := source.SoldeDisponible()
		if req.Montant > disponible {
			cond := organisation.Conditions[source.Type]
			return errMetier{400,
				"Solde insuffisant. Le compte source doit conserver au minimum " +
					formaterFcfa(cond.MinimumEnCompte) + ". Virement maximum : " +
					formaterFcfa(disponible) + ".",
				"SOLDE_INSUFFISANT"}
		}

		refEnvoi, err := prochaineReference(tx, claims.AgenceCode)
		if err != nil {
			return err
		}

		soldeSourceApres := source.Solde - req.Montant
		txEnvoi = Transaction{
			Reference:           refEnvoi,
			CompteID:            sourceID,
			CompteDestinationID: &destID,
			Type:                TxTransfertEnvoi,
			Canal:               CanalVirement,
			Statut:              TxConfirme,
			Montant:             req.Montant,
			SoldeAvant:          source.Solde,
			SoldeApres:          soldeSourceApres,
			Description:         optionnel(req.Description),
			AgenceCode:          claims.AgenceCode,
			EffectuePar:         claims.UtilisateurID,
		}
		if err := tx.Create(&txEnvoi).Error; err != nil {
			return err
		}

		refReception, err := prochaineReference(tx, claims.AgenceCode)
		if err != nil {
			return err
		}

		soldeDestApres := destination.Solde + req.Montant
		txReception := Transaction{
			Reference:           refReception,
			CompteID:            destID,
			CompteDestinationID: &sourceID,
			Type:                TxTransfertReception,
			Canal:               CanalVirement,
			Statut:              TxConfirme,
			Montant:             req.Montant,
			SoldeAvant:          destination.Solde,
			SoldeApres:          soldeDestApres,
			Description:         optionnel(req.Description),
			AgenceCode:          destination.AgenceCode,
			EffectuePar:         claims.UtilisateurID,
		}
		if err := tx.Create(&txReception).Error; err != nil {
			return err
		}

		if err := majSolde(tx, sourceID, soldeSourceApres); err != nil {
			return err
		}
		if err := majSolde(tx, destID, soldeDestApres); err != nil {
			return err
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           audit.ActionVirement,
			SchemaCible:      "transactions",
			TableCible:       "transactions",
			EnregistrementID: &txEnvoi.ID,
			Details: map[string]any{
				"reference": refEnvoi, "montant": req.Montant,
				"source": source.NumeroCompte, "destination": destination.NumeroCompte,
			},
			IP:         c.ClientIP(),
			AgenceCode: claims.AgenceCode,
		})

		if err := audit.AFileDattente(tx, claims.AgenceCode, "transactions", "transactions",
			audit.OpInsert, txEnvoi.ID, txEnvoi); err != nil {
			return err
		}
		return audit.AFileDattente(tx, claims.AgenceCode, "transactions", "transactions",
			audit.OpInsert, txReception.ID, txReception)
	})
	if err != nil {
		repondreErreur(c, err, "virement")
		return
	}

	response.Cree(c, txEnvoi)
}

// ─── Validation Direction Générale ──────────────────────────────────────────

func (s *Serveur) enAttenteValidation(c *gin.Context) {
	var transactions []Transaction
	err := s.db.Where("statut = ? AND necessite_validation = true", TxEnAttenteValidation).
		Order("created_at").
		Find(&transactions).Error
	if err != nil {
		response.Interne(c, err, "enAttenteValidation")
		return
	}
	response.OK(c, transactions)
}

type requeteValidationDG struct {
	Decision string `json:"decision" binding:"required,oneof=approuver rejeter"`
	Motif    string `json:"motif"`
}

func (s *Serveur) validerRetrait(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var req requeteValidationDG
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "La décision doit être « approuver » ou « rejeter »", "DECISION_INVALIDE")
		return
	}
	if req.Decision == "rejeter" && strings.TrimSpace(req.Motif) == "" {
		response.Invalide(c, "Un motif est obligatoire pour rejeter un retrait", "MOTIF_REQUIS")
		return
	}

	var transaction Transaction
	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&transaction, "id = ?", id).Error; err != nil {
			return errMetier{404, "Transaction introuvable", "TRANSACTION_INTROUVABLE"}
		}
		if transaction.Statut != TxEnAttenteValidation {
			return errMetier{400, "Cette transaction a déjà été traitée", "DEJA_TRAITE"}
		}

		maintenant := time.Now()
		maj := map[string]any{
			"valide_par": claims.UtilisateurID,
			"valide_le":  maintenant,
		}

		if req.Decision == "approuver" {
			// Le solde est vérifié à nouveau : il a pu bouger depuis la demande.
			compte, err := chargerCompteVerrouille(tx, transaction.CompteID)
			if err != nil {
				return errMetier{404, "Compte introuvable", "COMPTE_INTROUVABLE"}
			}

			disponible := compte.SoldeDisponible()
			if transaction.Montant > disponible {
				return errMetier{400,
					"Le solde du compte a changé depuis la demande. Disponible : " +
						formaterFcfa(disponible) + ". Le retrait ne peut plus être approuvé.",
					"SOLDE_INSUFFISANT"}
			}

			nouveauSolde := compte.Solde - transaction.Montant
			maj["statut"] = TxConfirme
			maj["solde_avant"] = compte.Solde
			maj["solde_apres"] = nouveauSolde

			if err := majSolde(tx, transaction.CompteID, nouveauSolde); err != nil {
				return err
			}
			transaction.Statut = TxConfirme
			transaction.SoldeAvant = compte.Solde
			transaction.SoldeApres = nouveauSolde
		} else {
			maj["statut"] = TxRejete
			maj["motif_rejet"] = req.Motif
			transaction.Statut = TxRejete
			transaction.MotifRejet = &req.Motif
		}

		if err := tx.Model(&Transaction{}).Where("id = ?", id).Updates(maj).Error; err != nil {
			return err
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    claims.UtilisateurID,
			Action:           audit.ActionValidationRetraitDG,
			SchemaCible:      "transactions",
			TableCible:       "transactions",
			EnregistrementID: &id,
			Details: map[string]any{
				"reference": transaction.Reference,
				"montant":   transaction.Montant,
				"decision":  req.Decision,
				"motif":     req.Motif,
			},
			IP:         c.ClientIP(),
			AgenceCode: claims.AgenceCode,
		})

		return audit.AFileDattente(tx, claims.AgenceCode, "transactions", "transactions",
			audit.OpUpdate, id, maj)
	})
	if err != nil {
		repondreErreur(c, err, "validerRetrait")
		return
	}

	transaction.ValidePar = &claims.UtilisateurID
	response.OK(c, transaction)
}

// ─── Consultation ───────────────────────────────────────────────────────────

// comptesDu renvoie les identifiants des comptes d'un sociétaire.
//
// Sert à cantonner un client à ses propres écritures : sans cette borne, une
// requête sur l'historique lui rendrait les mouvements de toute son agence.
func (s *Serveur) comptesDu(utilisateurID uuid.UUID) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	err := s.db.Model(&CompteLecture{}).
		Where("utilisateur_id = ?", utilisateurID).
		Pluck("id", &ids).Error
	return ids, err
}

func (s *Serveur) lister(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	q := s.db.Model(&Transaction{})
	if claims.Role != organisation.RoleDirectionGenerale {
		q = q.Where("agence_code = ?", claims.AgenceCode)
	}

	// Un sociétaire ne consulte que ses propres comptes. Le filtre porte sur
	// les deux côtés d'un virement : celui qui reçoit doit voir l'écriture
	// autant que celui qui l'a émise.
	if claims.Role == organisation.RoleClient {
		ids, err := s.comptesDu(claims.UtilisateurID)
		if err != nil {
			response.Interne(c, err, "lister/comptes")
			return
		}
		if len(ids) == 0 {
			response.OK(c, []Transaction{})
			return
		}
		q = q.Where("compte_id IN ? OR compte_destination_id IN ?", ids, ids)
	}

	if compteID := c.Query("compteId"); compteID != "" {
		id, err := uuid.Parse(compteID)
		if err != nil {
			response.Invalide(c, "Identifiant de compte invalide", "ID_INVALIDE")
			return
		}
		q = q.Where("compte_id = ?", id)
	}
	if statut := c.Query("statut"); statut != "" {
		q = q.Where("statut = ?", statut)
	}

	limite := 50
	if v := c.Query("limite"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 200 {
			limite = n
		}
	}

	var transactions []Transaction
	if err := q.Order("created_at DESC").Limit(limite).Find(&transactions).Error; err != nil {
		response.Interne(c, err, "lister")
		return
	}
	response.OK(c, transactions)
}

// detail rend une transaction seule, avec de quoi éditer un reçu.
//
// L'historique est plafonné à 200 lignes : rechercher dedans pour retrouver
// une opération d'il y a six mois ne marcherait pas. Le sociétaire qui veut
// rééditer un vieux reçu doit pouvoir demander la transaction par sa
// référence, quel que soit son âge.
func (s *Serveur) detail(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant de transaction invalide", "ID_INVALIDE")
		return
	}

	var t Transaction
	if err := s.db.First(&t, "id = ?", id).Error; err != nil {
		response.Introuvable(c, "Transaction introuvable")
		return
	}

	// Le personnel voit ce qui s'est passé dans son agence ; la Direction
	// Générale voit tout le réseau ; le sociétaire, ses seuls comptes.
	autorise := false
	switch claims.Role {
	case organisation.RoleDirectionGenerale:
		autorise = true
	case organisation.RoleClient:
		ids, err := s.comptesDu(claims.UtilisateurID)
		if err != nil {
			response.Interne(c, err, "detail/comptes")
			return
		}
		for _, cid := range ids {
			if cid == t.CompteID || (t.CompteDestinationID != nil && cid == *t.CompteDestinationID) {
				autorise = true
				break
			}
		}
	default:
		autorise = t.AgenceCode == claims.AgenceCode
	}

	// Même réponse qu'une transaction absente : distinguer les deux
	// permettrait de tester l'existence d'une référence qu'on ne possède pas.
	if !autorise {
		response.Introuvable(c, "Transaction introuvable")
		return
	}

	response.OK(c, t)
}

// ─── Erreurs métier ─────────────────────────────────────────────────────────

// errMetier porte un message déjà rédigé pour l'utilisateur final.
type errMetier struct {
	statut  int
	message string
	code    string
}

func (e errMetier) Error() string { return e.message }

func repondreErreur(c *gin.Context, err error, contexte string) {
	if e, ok := err.(errMetier); ok {
		response.Erreur(c, e.statut, e.message, e.code)
		return
	}
	response.Interne(c, err, contexte)
}

// ─── Utilitaires ────────────────────────────────────────────────────────────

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
