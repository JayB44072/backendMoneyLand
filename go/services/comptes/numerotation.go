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

// prochainNumeroSocietaire produit un identifiant de la forme ML-BSA-2026-0042.
//
// Le compteur est calculé sous verrou de transaction pour éviter que deux
// guichets de la même agence n'attribuent le même numéro simultanément.
func prochainNumeroSocietaire(tx *gorm.DB, agenceCode string) (string, error) {
	annee := time.Now().Year()
	prefixe := fmt.Sprintf("ML-%s-%d-", agenceCode, annee)

	var compte int64
	err := tx.Raw(
		`SELECT COUNT(*) FROM auth.utilisateurs WHERE numero_societaire LIKE ?`,
		prefixe+"%",
	).Scan(&compte).Error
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
//
// Les comptes association et entreprise exigent une photo 4x4 et la CNI
// recto-verso de *chaque* signataire : les pièces sont donc dupliquées et
// numérotées par signataire, sans quoi le guichet ne saurait pas laquelle
// manque.
func documentsRequis(produit organisation.CodeProduit, nombreSignataires int) []string {
	// plan_localisation est une coordonnée GPS textuelle, pas un fichier scannable.
	// Elle est stockée dans comptes_bancaires.localisation, pas dans documents_kyc.
	commun := []string{"cni_recto", "cni_verso", "selfie", "photo_4x4"}

	switch produit {
	case organisation.ProduitCA:
		docs := append([]string{}, commun...)
		docs = append(docs,
			"recepisse",      // récépissé de déclaration
			"statuts",        // statuts de l'association
			"pv_election",    // PV d'élection des membres du bureau
			"pv_signataires", // PV de l'assemblée désignant les signataires
		)
		return append(docs, piecesSignataires(nombreSignataires)...)
	case organisation.ProduitCE:
		docs := append([]string{}, commun...)
		docs = append(docs,
			"carte_contribuable",
			"attestation_non_redevance",
			"registre_commerce",
			"statuts_societe",
			"pouvoir_dirigeants",
		)
		return append(docs, piecesSignataires(nombreSignataires)...)
	default:
		return commun
	}
}

// NombreSignatairesMax borne la saisie : au-delà, c'est une erreur de frappe
// plutôt qu'un bureau réel, et chaque signataire crée trois lignes de pièces.
const NombreSignatairesMax = 10

// piecesSignataires produit les pièces attendues pour chaque signataire :
// photo 4x4, CNI recto et CNI verso.
func piecesSignataires(nombre int) []string {
	if nombre < 1 {
		return nil
	}
	if nombre > NombreSignatairesMax {
		nombre = NombreSignatairesMax
	}

	pieces := make([]string, 0, nombre*3)
	for i := 1; i <= nombre; i++ {
		pieces = append(pieces,
			fmt.Sprintf("signataire%d_photo_4x4", i),
			fmt.Sprintf("signataire%d_cni_recto", i),
			fmt.Sprintf("signataire%d_cni_verso", i),
		)
	}
	return pieces
}
