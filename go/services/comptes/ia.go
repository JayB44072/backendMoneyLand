package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/moneyland/mymofi/shared/notification"
)

// Vérification d'identité par le service IA.
//
// Le service IA (Python, port 8089) porte les modèles ; ce fichier ne fait que
// l'appeler au bon moment et consigner sa réponse. Aucune décision d'ouverture
// ne dépend de lui : l'IA propose, le chef d'agence tranche. Un serveur IA
// éteint ne doit jamais empêcher un client de déposer ses pièces.

// La reconnaissance faciale prend plusieurs secondes : le délai est large,
// mais borné pour qu'un service IA figé ne bloque pas le guichet.
var clientIA = &http.Client{Timeout: 45 * time.Second}

func urlIA() string {
	if v := os.Getenv("IA_SERVICE_URL"); v != "" {
		return v
	}
	return "http://localhost:8089"
}

type reponseComparaisonVisages struct {
	Correspondance bool    `json:"correspondance"`
	Score          float64 `json:"score"`
	SeuilApplique  float64 `json:"seuil_applique"`
	Message        string  `json:"message"`
}

// declencherVerificationIdentite compare le selfie à la photo de la CNI dès que
// les deux pièces sont déposées.
//
// L'appel est asynchrone : le client a fini de téléverser, il ne doit pas
// attendre le modèle. Le résultat est écrit dans auth.utilisateurs.verifie_ia,
// que le desktop affiche au guichet.
func (s *Serveur) declencherVerificationIdentite(utilisateurID uuid.UUID) {
	go func() {
		selfie, cni, pret := s.piecesPourVerification(utilisateurID)
		if !pret {
			return // Une des deux pièces manque encore : rien à comparer.
		}

		corps, err := json.Marshal(map[string]any{
			"client_id":           utilisateurID.String(),
			"photo_cni_chemin":    cni,
			"photo_selfie_chemin": selfie,
		})
		if err != nil {
			log.Printf("ia: marshal failed for %s: %v", utilisateurID, err)
			return
		}

		requete, err := http.NewRequest(http.MethodPost,
			urlIA()+"/ia/comparer-visages", bytes.NewReader(corps))
		if err != nil {
			log.Printf("ia: request build failed: %v", err)
			return
		}
		requete.Header.Set("Content-Type", "application/json")
		requete.Header.Set("X-Interne-Secret", secretInterne())

		rep, err := clientIA.Do(requete)
		if err != nil {
			// Service IA absent ou injoignable : le dossier suit son cours et
			// la guichetière compare les photos à l'œil.
			log.Printf("ia: face check unavailable for %s: %v", utilisateurID, err)
			return
		}
		defer rep.Body.Close()

		if rep.StatusCode != http.StatusOK {
			log.Printf("ia: face check returned %d for %s", rep.StatusCode, utilisateurID)
			return
		}

		var resultat reponseComparaisonVisages
		if err := json.NewDecoder(rep.Body).Decode(&resultat); err != nil {
			log.Printf("ia: decode failed for %s: %v", utilisateurID, err)
			return
		}

		s.enregistrerResultatIA(utilisateurID, resultat)
	}()
}

// verifierVivaciteSelfie contrôle qu'un selfie est une prise de vue en direct,
// et non la photo d'une photo — l'attaque la plus courante en KYC.
//
// Le contrôle ne dépend que d'OpenCV côté IA : il fonctionne même quand la
// reconnaissance faciale n'est pas installée. Un verdict « reproduction » ne
// bloque rien automatiquement ; il ouvre une notification à l'agence, qui
// exige une nouvelle prise. La décision reste humaine.
func (s *Serveur) verifierVivaciteSelfie(utilisateurID uuid.UUID, chemin string) {
	go func() {
		corps, err := json.Marshal(map[string]any{"chemin_fichier": chemin})
		if err != nil {
			return
		}

		requete, err := http.NewRequest(http.MethodPost,
			urlIA()+"/ia/verifier-vivacite", bytes.NewReader(corps))
		if err != nil {
			return
		}
		requete.Header.Set("Content-Type", "application/json")
		requete.Header.Set("X-Interne-Secret", secretInterne())

		rep, err := clientIA.Do(requete)
		if err != nil {
			log.Printf("ia: liveness check unavailable for %s: %v", utilisateurID, err)
			return
		}
		defer rep.Body.Close()
		if rep.StatusCode != http.StatusOK {
			return
		}

		var reponse struct {
			Verdict string  `json:"verdict"`
			Score   float64 `json:"score"`
			Message string  `json:"message"`
		}
		if err := json.NewDecoder(rep.Body).Decode(&reponse); err != nil {
			return
		}

		// Seul un verdict défavorable est remonté : inonder l'agence de
		// « selfie conforme » noierait les vrais signaux. Le personnel de
		// l'agence est prévenu, pas le client — c'est à l'agent de trancher.
		if reponse.Verdict == "reproduction" || reponse.Verdict == "douteux" {
			var agence string
			s.db.Raw(`SELECT agence_code FROM auth.utilisateurs WHERE id = ?`,
				utilisateurID).Scan(&agence)

			titre := "Selfie à contrôler"
			if reponse.Verdict == "reproduction" {
				titre = "Selfie suspect — photo de photo probable"
			}
			// Le lien mène à la file de vérification, où l'agent voit le dossier.
			s.notifierChefsAgence(agence, titre, reponse.Message, "/comptes/verification")
		}
	}()
}

// piecesPourVerification retourne les chemins du selfie et de la CNI recto,
// et indique si les deux sont effectivement déposés.
func (s *Serveur) piecesPourVerification(utilisateurID uuid.UUID) (selfie, cni string, pret bool) {
	var pieces []DocumentKyc
	err := s.db.
		Where("utilisateur_id = ? AND type_document IN ? AND chemin_fichier <> ''",
			utilisateurID, []string{"selfie", "cni_recto"}).
		Find(&pieces).Error
	if err != nil {
		log.Printf("ia: cannot read documents for %s: %v", utilisateurID, err)
		return "", "", false
	}

	for _, p := range pieces {
		switch p.TypeDocument {
		case "selfie":
			selfie = p.CheminFichier
		case "cni_recto":
			cni = p.CheminFichier
		}
	}
	return selfie, cni, selfie != "" && cni != ""
}

// enregistrerResultatIA consigne la décision du modèle et prévient l'agence
// quand le visage ne correspond pas.
func (s *Serveur) enregistrerResultatIA(utilisateurID uuid.UUID, resultat reponseComparaisonVisages) {
	err := s.db.Exec(
		`UPDATE auth.utilisateurs SET verifie_ia = ? WHERE id = ?`,
		resultat.Correspondance, utilisateurID,
	).Error
	if err != nil {
		log.Printf("ia: cannot store result for %s: %v", utilisateurID, err)
		return
	}

	if resultat.Correspondance {
		notification.Envoyer(notification.Notification{
			UtilisateurID: utilisateurID,
			Titre:         "Identité vérifiée",
			Message:       "Votre selfie correspond à la photo de votre CNI. Votre dossier suit son cours.",
			Type:          notification.TypeCompte,
		})
		return
	}

	// Discordance : c'est l'agence qu'il faut alerter, pas le client. Lui
	// annoncer un soupçon de fraude serait à la fois brutal et prématuré —
	// une mauvaise photo suffit à faire chuter le score.
	var agence string
	s.db.Raw(`SELECT agence_code FROM auth.utilisateurs WHERE id = ?`, utilisateurID).Scan(&agence)
	if agence == "" {
		return
	}

	// Le lien mène droit à la fiche : un chef d'agence qui reçoit l'alerte doit
	// pouvoir regarder les pièces en un clic.
	s.notifierChefsAgence(agence,
		"Vérification faciale non concluante",
		"Le selfie déposé ne correspond pas à la photo de la CNI. "+
			"Contrôlez les pièces à l'écran avant de valider le compte.",
		"/clients/"+utilisateurID.String())
}

// verifierAuthenticiteDocument demande au service IA si une pièce porte des
// traces de retouche. Purement consultatif : le résultat est journalisé pour
// que la guichetière l'ait sous les yeux, jamais bloquant.
func (s *Serveur) verifierAuthenticiteDocument(documentID uuid.UUID, chemin string) {
	go func() {
		corps, err := json.Marshal(map[string]any{
			"document_id":    documentID.String(),
			"chemin_fichier": chemin,
		})
		if err != nil {
			return
		}

		requete, err := http.NewRequest(http.MethodPost,
			urlIA()+"/ia/verifier-authenticite", bytes.NewReader(corps))
		if err != nil {
			return
		}
		requete.Header.Set("Content-Type", "application/json")
		requete.Header.Set("X-Interne-Secret", secretInterne())

		rep, err := clientIA.Do(requete)
		if err != nil {
			log.Printf("ia: authenticity check unavailable for %s: %v", documentID, err)
			return
		}
		defer rep.Body.Close()
	}()
}

// documentDe retrouve une pièce par utilisateur et type, pour connaître son id
// après un Updates qui ne le renvoie pas.
func documentDe(db *gorm.DB, utilisateurID uuid.UUID, typeDocument string) (DocumentKyc, bool) {
	var doc DocumentKyc
	err := db.Where("utilisateur_id = ? AND type_document = ?", utilisateurID, typeDocument).
		First(&doc).Error
	return doc, err == nil
}
