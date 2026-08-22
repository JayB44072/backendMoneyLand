package main

import (
	"crypto/subtle"
	"os"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/moneyland/mymofi/shared/audit"
	"github.com/moneyland/mymofi/shared/organisation"
	"github.com/moneyland/mymofi/shared/response"
)

// Mouvements décidés par le système, sans session d'utilisateur.
//
// Certaines écritures n'ont pas d'auteur humain : la cagnotte d'une tontine
// versée à son échéance, la part de pénalité redistribuée aux membres à jour.
// Elles ne peuvent pas emprunter les routes ordinaires, qui exigent un jeton
// porteur d'une identité et vérifient que le client est bien titulaire du
// compte — ici, personne n'a cliqué.
//
// Ces routes ne sont jamais joignables depuis une application : la Gateway
// refuse tout chemin commençant par « /interne ». Le secret partagé ferme la
// porte à un appel émis depuis le réseau de l'agence.

// secretInterne protège les routes de service à service.
//
// Sans secret configuré, les routes sont refusées plutôt qu'ouvertes : une
// variable d'environnement oubliée doit interrompre la fonctionnalité, pas
// exposer un virement libre.
func secretInterne() gin.HandlerFunc {
	attendu := os.Getenv("SECRET_INTERNE")
	return func(c *gin.Context) {
		if attendu == "" {
			response.Erreur(c, 503,
				"Service interne non configuré", "SECRET_INTERNE_ABSENT")
			c.Abort()
			return
		}
		fourni := c.GetHeader("X-Secret-Interne")
		// Comparaison à temps constant : une comparaison ordinaire laisse
		// deviner le secret caractère par caractère.
		if subtle.ConstantTimeCompare([]byte(fourni), []byte(attendu)) != 1 {
			response.Erreur(c, 403, "Accès refusé", "NON_AUTORISE")
			c.Abort()
			return
		}
		c.Next()
	}
}

type requeteMouvementSysteme struct {
	CompteID    string `json:"compteId" binding:"required"`
	Montant     int64  `json:"montant" binding:"required,gt=0"`
	Description string `json:"description" binding:"required"`
	// Origine métier du mouvement — « tontine_cagnotte », « tontine_penalite ».
	// Journalisée pour qu'un écart puisse être rattaché à sa cause.
	Origine string `json:"origine"`
}

// crediterInterne verse une somme sur un compte, à l'initiative du système.
//
// Le coffre de l'agence n'est pas mouvementé : cet argent ne vient pas de la
// caisse, il circule entre sociétaires. Le compter comme une entrée d'espèces
// gonflerait la trésorerie d'un montant qui n'existe pas physiquement.
func (s *Serveur) crediterInterne(c *gin.Context) {
	var req requeteMouvementSysteme
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Compte et montant supérieur à zéro requis", "CHAMPS_MANQUANTS")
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
			return errMetier{400, "Ce compte n'est pas actif", "COMPTE_INACTIF"}
		}

		reference, err := prochaineReference(tx, compte.AgenceCode)
		if err != nil {
			return err
		}

		nouveauSolde := compte.Solde + req.Montant
		transaction = Transaction{
			Reference:   reference,
			CompteID:    compteID,
			Type:        TxDepot,
			Canal:       CanalVirement,
			Statut:      TxConfirme,
			Montant:     req.Montant,
			SoldeAvant:  compte.Solde,
			SoldeApres:  nouveauSolde,
			Description: optionnel(req.Description),
			AgenceCode:  compte.AgenceCode,
			// L'auteur est le titulaire lui-même : aucun agent n'est
			// intervenu, et attribuer l'écriture à un agent au hasard
			// fausserait la traçabilité.
			EffectuePar: compte.UtilisateurID,
		}
		if err := tx.Create(&transaction).Error; err != nil {
			return err
		}
		if err := majSolde(tx, compteID, nouveauSolde); err != nil {
			return err
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    compte.UtilisateurID,
			Action:           audit.ActionDepot,
			SchemaCible:      "transactions",
			TableCible:       "transactions",
			EnregistrementID: &transaction.ID,
			Details: map[string]any{
				"reference": reference,
				"montant":   req.Montant,
				"origine":   req.Origine,
				"systeme":   true,
			},
			IP:         c.ClientIP(),
			AgenceCode: compte.AgenceCode,
		})

		return audit.AFileDattente(tx, compte.AgenceCode, "transactions", "transactions",
			audit.OpInsert, transaction.ID, transaction)
	})
	if err != nil {
		repondreErreur(c, err, "crediterInterne")
		return
	}

	response.Cree(c, transaction)
}

// debiterInterne prélève une somme sur un compte, à l'initiative du système.
//
// Sert aux pénalités de tontine : le retardataire doit les supporter sans
// qu'aucun agent n'ait à les saisir. Le solde minimum du produit n'est pas
// opposable ici — une pénalité contractuellement due se prélève, même si elle
// entame la réserve. En revanche un solde qui ne couvre pas la somme fait
// échouer l'opération : le compte ne passe jamais en négatif.
func (s *Serveur) debiterInterne(c *gin.Context) {
	var req requeteMouvementSysteme
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Compte et montant supérieur à zéro requis", "CHAMPS_MANQUANTS")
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
			return errMetier{400, "Ce compte n'est pas actif", "COMPTE_INACTIF"}
		}
		if compte.Solde < req.Montant {
			return errMetier{400,
				"Solde insuffisant pour ce prélèvement", "SOLDE_INSUFFISANT"}
		}

		reference, err := prochaineReference(tx, compte.AgenceCode)
		if err != nil {
			return err
		}

		nouveauSolde := compte.Solde - req.Montant
		transaction = Transaction{
			Reference:   reference,
			CompteID:    compteID,
			Type:        TxRetrait,
			Canal:       CanalVirement,
			Statut:      TxConfirme,
			Montant:     req.Montant,
			SoldeAvant:  compte.Solde,
			SoldeApres:  nouveauSolde,
			Description: optionnel(req.Description),
			AgenceCode:  compte.AgenceCode,
			EffectuePar: compte.UtilisateurID,
		}
		if err := tx.Create(&transaction).Error; err != nil {
			return err
		}
		if err := majSolde(tx, compteID, nouveauSolde); err != nil {
			return err
		}

		audit.Journaliser(tx, audit.Entree{
			UtilisateurID:    compte.UtilisateurID,
			Action:           audit.ActionRetrait,
			SchemaCible:      "transactions",
			TableCible:       "transactions",
			EnregistrementID: &transaction.ID,
			Details: map[string]any{
				"reference": reference, "montant": req.Montant,
				"origine": req.Origine, "systeme": true,
			},
			IP:         c.ClientIP(),
			AgenceCode: compte.AgenceCode,
		})

		return audit.AFileDattente(tx, compte.AgenceCode, "transactions", "transactions",
			audit.OpInsert, transaction.ID, transaction)
	})
	if err != nil {
		repondreErreur(c, err, "debiterInterne")
		return
	}

	response.Cree(c, transaction)
}

type requeteProduitCoffre struct {
	Montant int64  `json:"montant" binding:"required,gt=0"`
	Motif   string `json:"motif" binding:"required"`
	Origine string `json:"origine"`
}

// crediterCoffreProduit verse à une agence un revenu qui lui revient.
//
// Contrairement à un dépôt de sociétaire, cette somme n'entre pas par la
// caisse : elle est prélevée sur le compte d'un client et devient un produit
// de l'agence. Le mouvement est tracé au grand livre du coffre pour que le
// chef d'agence puisse en rendre compte.
func (s *Serveur) crediterCoffreProduit(c *gin.Context) {
	agence := c.Param("agenceCode")
	if !organisation.CodeAgenceValide(agence) {
		response.Invalide(c, "Code agence inconnu", "AGENCE_INVALIDE")
		return
	}

	var req requeteProduitCoffre
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Montant et motif requis", "CHAMPS_MANQUANTS")
		return
	}

	var coffre CoffreAgence
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var err error
		coffre, err = bougerCoffre(tx, agence, CoffreProduit, MouvementEntree,
			req.Montant, req.Motif, nil, uuid.Nil)
		return err
	})
	if err != nil {
		repondreErreur(c, err, "crediterCoffreProduit")
		return
	}

	response.Cree(c, gin.H{"agenceCode": agence, "soldeCoffre": coffre.Solde})
}
