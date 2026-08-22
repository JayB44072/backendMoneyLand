package main

import (
	"log"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/moneyland/mymofi/shared/notification"
)

// Reprise des opérations gelées faute de liquidités.
//
// Un retrait qu'une agence n'a pas pu servir n'est pas refusé : il est mis en
// attente, le siège est sollicité, et l'opération repart d'elle-même dès que
// les fonds arrivent. Le client n'a rien à ressaisir.

// rejouerOperationsGelees sert les opérations en attente d'une agence, dans
// leur ordre d'arrivée, tant que le coffre le permet.
//
// L'ordre chronologique compte : le premier client à s'être présenté doit
// être le premier servi, sinon un approvisionnement partiel profiterait au
// dernier arrivé.
func (s *Serveur) rejouerOperationsGelees(agenceCode string) int {
	var gelees []Transaction
	if err := s.db.Where("agence_code = ? AND statut = ?", agenceCode, TxEnAttenteFonds).
		Order("created_at").Limit(200).Find(&gelees).Error; err != nil {
		log.Printf("tresorerie: frozen ops lookup failed (%s): %v", agenceCode, err)
		return 0
	}

	servies := 0
	for _, gelee := range gelees {
		if err := s.servirOperationGelee(gelee); err != nil {
			// Coffre de nouveau à sec : les suivantes attendront le prochain
			// approvisionnement, inutile de les parcourir toutes.
			if _, insuffisant := err.(errMetier); insuffisant {
				break
			}
			log.Printf("tresorerie: replay failed (tx=%s): %v", gelee.ID, err)
			continue
		}
		servies++
	}
	return servies
}

// servirOperationGelee exécute enfin le mouvement : débit du compte, sortie
// du coffre, transaction confirmée.
func (s *Serveur) servirOperationGelee(gelee Transaction) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		// Relecture sous verrou : deux approvisionnements simultanés ne
		// doivent pas servir deux fois la même opération.
		var courante Transaction
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			First(&courante, "id = ?", gelee.ID).Error; err != nil {
			return err
		}
		if courante.Statut != TxEnAttenteFonds {
			return nil
		}

		compte, err := chargerCompteVerrouille(tx, courante.CompteID)
		if err != nil {
			return errMetier{404, "Compte introuvable", "COMPTE_INTROUVABLE"}
		}

		coffre, err := chargerCoffreVerrouille(tx, courante.AgenceCode)
		if err != nil {
			return err
		}
		if coffre.Solde < courante.Montant {
			return errMetier{400, "Fonds toujours insuffisants", "COFFRE_INSUFFISANT"}
		}

		// Le solde du client a pu bouger depuis la mise en attente : on
		// revérifie plutôt que de faire confiance au montant calculé alors.
		disponible := compte.SoldeDisponible()
		if courante.Montant > disponible {
			maintenant := time.Now()
			motif := "Le solde du compte ne couvre plus ce retrait"
			if err := tx.Model(&Transaction{}).Where("id = ?", courante.ID).
				Updates(map[string]any{
					"statut":      TxRejete,
					"motif_rejet": motif,
					"valide_le":   maintenant,
				}).Error; err != nil {
				return err
			}
			notification.Envoyer(notification.Notification{
				UtilisateurID: compte.UtilisateurID,
				Titre:         "Retrait annulé",
				Message:       motif + ". Aucun montant n'a été débité.",
				Type:          notification.TypeTransaction,
				CibleID:       &courante.ID,
			})
			return nil
		}

		nouveauSolde := compte.Solde - courante.Montant
		if err := majSolde(tx, courante.CompteID, nouveauSolde); err != nil {
			return err
		}
		if _, err := bougerCoffre(tx, courante.AgenceCode, CoffreRetrait, MouvementSortie,
			courante.Montant, "Retrait différé "+courante.Reference,
			&courante.ID, courante.EffectuePar); err != nil {
			return err
		}

		maintenant := time.Now()
		if err := tx.Model(&Transaction{}).Where("id = ?", courante.ID).
			Updates(map[string]any{
				"statut":      TxConfirme,
				"solde_avant": compte.Solde,
				"solde_apres": nouveauSolde,
				"valide_le":   maintenant,
			}).Error; err != nil {
			return err
		}

		notification.Envoyer(notification.Notification{
			UtilisateurID: compte.UtilisateurID,
			Titre:         "Retrait disponible",
			Message: "Votre demande de retrait de " + formaterFcfa(courante.Montant) +
				" a été finalisée. Vous pouvez retirer votre argent à l'agence.",
			Type:    notification.TypeTransaction,
			CibleID: &courante.ID,
		})
		return nil
	})
}
