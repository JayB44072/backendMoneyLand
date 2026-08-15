package main

import (
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// refuserSiClientRestreint interdit toute écriture au nom d'un client bloqué
// ou désactivé par son agence.
//
// Le contrôle porte sur le titulaire et non sur l'agent connecté : une
// restriction doit tenir quel que soit le canal emprunté pour la contourner —
// mobile, guichet ou synchronisation différée. Sans ce garde-fou, un client
// bloqué pouvait encore ouvrir un compte depuis l'application.
//
// L'échéance est évaluée par PostgreSQL : l'horloge d'un poste d'agence peut
// dériver, celle de la base fait foi.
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
		return fmt.Errorf("CLIENT_DESACTIVE")
	}
	if etat.EnLectureSeule {
		if etat.MotifRestriction != nil && *etat.MotifRestriction != "" {
			return fmt.Errorf("CLIENT_RESTREINT:%s", *etat.MotifRestriction)
		}
		return fmt.Errorf("CLIENT_RESTREINT")
	}
	return nil
}
