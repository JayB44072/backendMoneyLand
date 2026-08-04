package main

import (
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/moneyland/mymofi/shared/organisation"
)

// Numérotation des membres et des comptes.
//
// Le code agence est intégré au numéro : deux agences hors ligne en même temps
// ne peuvent pas produire le même identifiant, ce qui permet la synchronisation
// différée sans collision.

// prochainNumeroMembre produit un identifiant de la forme ML-BSA-2026-0042.
//
// Le compteur est calculé sous verrou de transaction pour éviter que deux
// guichets de la même agence n'attribuent le même numéro simultanément.
func prochainNumeroMembre(tx *gorm.DB, agenceCode string) (string, error) {
	annee := time.Now().Year()
	prefixe := fmt.Sprintf("ML-%s-%d-", agenceCode, annee)

	var compte int64
	err := tx.Model(&Client{}).
		Where("numero_membre LIKE ?", prefixe+"%").
		Count(&compte).Error
	if err != nil {
		return "", err
	}

	return fmt.Sprintf("%s%04d", prefixe, compte+1), nil
}

// prochainNumeroCompte produit un identifiant de la forme BSA-EAV-00042.
func prochainNumeroCompte(tx *gorm.DB, agenceCode string, produit organisation.CodeProduit) (string, error) {
	prefixe := fmt.Sprintf("%s-%s-", agenceCode, produit)

	var compte int64
	err := tx.Model(&CompteBancaire{}).
		Where("numero_compte LIKE ?", prefixe+"%").
		Count(&compte).Error
	if err != nil {
		return "", err
	}

	return fmt.Sprintf("%s%05d", prefixe, compte+1), nil
}

// documentsRequis liste les pièces à fournir selon le produit souscrit.
// Source : plaquette commerciale officielle de MoneyLand Finances.
func documentsRequis(produit organisation.CodeProduit) []string {
	commun := []string{"cni_recto", "cni_verso", "selfie", "photo_4x4", "plan_localisation"}

	switch produit {
	case organisation.ProduitCA:
		return append(commun,
			"recepisse",       // récépissé de déclaration
			"statuts",         // statuts de l'association
			"pv_election",     // PV d'élection des membres du bureau
			"pv_signataires",  // PV de l'assemblée désignant les signataires
		)
	case organisation.ProduitCE:
		return append(commun,
			"carte_contribuable",
			"attestation_non_redevance",
			"registre_commerce",
			"statuts_societe",
			"pouvoir_dirigeants",
		)
	default:
		return commun
	}
}
