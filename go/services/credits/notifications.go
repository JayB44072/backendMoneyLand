package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/moneyland/mymofi/shared/notification"
	"github.com/moneyland/mymofi/shared/organisation"
)

// Notifications du service Crédits.
//
// Une demande qui monte au comité général doit être vue par la Direction
// Générale sans qu'elle ait à surveiller un écran : c'est la notification
// qui fait le lien entre la saisie en agence et la décision au siège.

func urlAuth() string {
	if v := os.Getenv("AUTH_SERVICE_URL"); v != "" {
		return v
	}
	return "http://localhost:8081"
}

func secretInterne() string {
	if v := os.Getenv("INTERNE_SECRET"); v != "" {
		return v
	}
	return "mymofi-interne-dev"
}

// idsPersonnel demande au service Auth qui tient les rôles visés.
//
// Un appel réseau plutôt qu'une jointure : le schéma auth ne nous appartient
// pas, et lire directement sa table nous rendrait solidaires de ses
// migrations.
func idsPersonnel(agenceCode string, roles ...organisation.Role) []uuid.UUID {
	liste := make([]string, 0, len(roles))
	for _, r := range roles {
		liste = append(liste, string(r))
	}

	url := urlAuth() + "/interne/ids-chefs-agence?role=" + strings.Join(liste, ",")
	if agenceCode != "" {
		url += "&agenceCode=" + agenceCode
	}

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("X-Interne-Secret", secretInterne())

	client := &http.Client{Timeout: 5 * time.Second}
	rep, err := client.Do(req)
	if err != nil || rep.StatusCode != 200 {
		log.Printf("credits: staff lookup failed (agence=%q): %v", agenceCode, err)
		return nil
	}
	defer rep.Body.Close()

	var corps struct {
		IDs []uuid.UUID `json:"ids"`
	}
	if err := json.NewDecoder(rep.Body).Decode(&corps); err != nil {
		return nil
	}
	return corps.IDs
}

func notifierRoles(ids []uuid.UUID, titre, message, lien string) {
	for _, id := range ids {
		notification.Envoyer(notification.Notification{
			UtilisateurID: id,
			Titre:         titre,
			Message:       message,
			Type:          notification.TypeCredit,
			Lien:          lien,
		})
	}
}

// notifierComiteGeneral prévient le siège d'un dossier qui relève de lui.
func notifierComiteGeneral(titre, message, lien string) {
	notifierRoles(idsPersonnel("",
		organisation.RoleDirectionGenerale,
		organisation.RoleComiteCreditGeneral,
	), titre, message, lien)
}

// notifierComiteAgence prévient le comité local et la direction du site.
func notifierComiteAgence(agenceCode, titre, message, lien string) {
	notifierRoles(idsPersonnel(agenceCode,
		organisation.RoleComiteCreditAgence,
		organisation.RoleDirecteurAgence,
		organisation.RoleRepresentantDirecteur,
	), titre, message, lien)
}

func nomAgence(code string) string {
	if a, ok := organisation.AgenceParCode(code); ok {
		return a.Nom
	}
	return code
}
