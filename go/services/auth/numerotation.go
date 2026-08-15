package main

import (
	"fmt"
	"log"
	"time"

	"gorm.io/gorm"

	"github.com/moneyland/mymofi/shared/organisation"
)

// prochainerRacine génère un identifiant unique de la forme "racine000001".
// Le compteur est global à tous les utilisateurs et calculé sous verrou
// de transaction pour éviter les doublons en cas d'inscriptions simultanées.
func prochainerRacine(tx *gorm.DB) (string, error) {
	var total int64
	if err := tx.Model(&Utilisateur{}).Count(&total).Error; err != nil {
		return "", err
	}
	return fmt.Sprintf("racine%06d", total+1), nil
}

// enrichirQualite complète une fiche publique avec les parts sociales acquises
// et la qualité qui en découle.
//
// Les parts vivent dans le schéma cotisations : ce service les lit en SQL brut
// plutôt que de les dupliquer, pour que la qualité affichée sur mobile soit la
// même que celle du desktop. En cas d'échec de lecture on reste sur « usager »
// — mieux vaut sous-annoncer la qualité que promettre à tort des dividendes.
func (s *Serveur) enrichirQualite(u *UtilisateurPublic) {
	var total int64
	err := s.db.Raw(
		`SELECT COALESCE(SUM(montant_total), 0)
		 FROM cotisations.souscriptions_parts
		 WHERE client_id = ? AND statut = 'actif'`, u.ID,
	).Scan(&total).Error
	if err != nil {
		log.Printf("qualite: parts sociales unreadable for %s: %v", u.ID, err)
		return
	}

	u.PartsSociales = total
	u.Qualite = string(organisation.Qualite(total))
}

// prochainNumeroSocietaire produit un identifiant de la forme ML-BSA-2026-0042.
// Compteur par agence et par année, calculé sous verrou de transaction.
func prochainNumeroSocietaire(tx *gorm.DB, agenceCode string) (string, error) {
	annee := time.Now().Year()
	prefixe := fmt.Sprintf("ML-%s-%d-", agenceCode, annee)

	var compte int64
	err := tx.Model(&Utilisateur{}).
		Where("numero_societaire LIKE ?", prefixe+"%").
		Count(&compte).Error
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%04d", prefixe, compte+1), nil
}
