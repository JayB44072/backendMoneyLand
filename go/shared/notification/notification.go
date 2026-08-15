// Package notification permet aux services Go de prévenir un utilisateur.
//
// Les notifications vivent dans le service Config (schéma preferences) : ce
// paquet appelle son endpoint interne. L'envoi est asynchrone et jamais
// bloquant — un dépôt réussi ne doit pas échouer parce que le service de
// notifications est indisponible.
package notification

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/google/uuid"
)

// Type de notification, aligné sur l'enum Prisma du service Config.
type Type string

const (
	TypeTransaction Type = "transaction"
	TypeCompte      Type = "compte"
	TypeCredit      Type = "credit"
	TypeEpargne     Type = "epargne"
	TypeAssurance   Type = "assurance"
	TypeSecurite    Type = "securite"
	TypeInformation Type = "information"
)

// Notification décrit le message envoyé à un utilisateur.
type Notification struct {
	UtilisateurID uuid.UUID  `json:"utilisateurId"`
	Titre         string     `json:"titre"`
	Message       string     `json:"message"`
	Type          Type       `json:"type,omitempty"`
	CibleID       *uuid.UUID `json:"cibleId,omitempty"`

	// Route ouverte au clic, côté desktop comme mobile (ex. « /clients/<id> »).
	// Une notification qui annonce une décision sans y mener oblige son
	// destinataire à retrouver la fiche à la main.
	Lien string `json:"lien,omitempty"`
}

var client = &http.Client{Timeout: 5 * time.Second}

func urlConfig() string {
	if v := os.Getenv("CONFIG_SERVICE_URL"); v != "" {
		return v
	}
	return "http://localhost:8088"
}

func secretInterne() string {
	if v := os.Getenv("INTERNE_SECRET"); v != "" {
		return v
	}
	return "mymofi-interne-dev"
}

// Envoyer transmet la notification au service Config, qui l'enregistre et
// pousse le push Expo. L'appel se fait dans une goroutine : l'appelant ne
// paie jamais la latence réseau ni les pannes du service de notifications.
func Envoyer(n Notification) {
	go func() {
		body, err := json.Marshal(n)
		if err != nil {
			log.Printf("notification: marshal failed: %v", err)
			return
		}

		req, err := http.NewRequest(http.MethodPost,
			urlConfig()+"/notifications/interne", bytes.NewReader(body))
		if err != nil {
			log.Printf("notification: request build failed: %v", err)
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Interne-Secret", secretInterne())

		rep, err := client.Do(req)
		if err != nil {
			log.Printf("notification: send failed (user %s): %v", n.UtilisateurID, err)
			return
		}
		defer rep.Body.Close()

		if rep.StatusCode >= 300 {
			log.Printf("notification: config service returned %d (user %s)",
				rep.StatusCode, n.UtilisateurID)
		}
	}()
}
