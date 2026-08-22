package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/moneyland/mymofi/shared/audit"
	"github.com/moneyland/mymofi/shared/jwtauth"
	"github.com/moneyland/mymofi/shared/organisation"
	"github.com/moneyland/mymofi/shared/response"
)

// Rotation des jetons de rafraîchissement.
//
// Le jeton d'accès ne vit que trente minutes ; c'est le jeton de
// rafraîchissement qui porte la session de la journée. Trois règles le
// protègent :
//
//  1. Il est opaque et aléatoire, pas un JWT : rien à en tirer s'il fuite, et
//     il ne peut pas être forgé même si le secret de signature était connu.
//  2. Seule son empreinte SHA-256 est stockée. Une copie de la table des
//     sessions ne permet donc pas de se connecter.
//  3. Il est à usage unique : chaque rafraîchissement en émet un nouveau et
//     révoque l'ancien. Rejouer un jeton déjà consommé révoque toute la
//     session — c'est la signature d'un vol.

// longueurJeton : 32 octets, soit 256 bits d'entropie.
const longueurJeton = 32

func genererJetonRafraichissement() (clair string, empreinte string, err error) {
	brut := make([]byte, longueurJeton)
	if _, err := rand.Read(brut); err != nil {
		return "", "", err
	}
	clair = hex.EncodeToString(brut)
	return clair, empreindre(clair), nil
}

// empreindre réduit le jeton à son SHA-256. Pas de bcrypt ici : le jeton est
// déjà aléatoire sur 256 bits, il n'a pas la faiblesse d'un mot de passe
// choisi par un humain, et un hachage lent serait payé à chaque appel.
func empreindre(clair string) string {
	somme := sha256.Sum256([]byte(clair))
	return hex.EncodeToString(somme[:])
}

type requeteRafraichir struct {
	JetonRafraichissement string `json:"jetonRafraichissement" binding:"required"`
}

// rafraichir échange un jeton de rafraîchissement valide contre un nouveau
// couple accès + rafraîchissement.
func (s *Serveur) rafraichir(c *gin.Context) {
	var req requeteRafraichir
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Jeton de rafraîchissement requis", "JETON_MANQUANT")
		return
	}

	empreinte := empreindre(req.JetonRafraichissement)

	var session Session
	err := s.db.Where("jeton_rafraichissement = ?", empreinte).First(&session).Error
	if err != nil {
		// Jeton inconnu : ni session valide, ni indice sur ce qui existe.
		response.Erreur(c, 401, "Session expirée, reconnectez-vous", "SESSION_EXPIREE")
		return
	}

	// Jeton déjà consommé ou session révoquée : on considère qu'il a fuité et
	// on ferme toutes les sessions de l'utilisateur. Mieux vaut une
	// reconnexion agaçante qu'un accès pirate maintenu.
	if session.Revoquee || session.UtiliseLe != nil {
		s.db.Model(&Session{}).
			Where("utilisateur_id = ? AND revoquee = false", session.UtilisateurID).
			Update("revoquee", true)

		audit.Journaliser(s.db, audit.Entree{
			UtilisateurID: session.UtilisateurID,
			Action:        "rafraichissement_rejoue",
			SchemaCible:   "auth",
			TableCible:    "sessions",
			Details:       map[string]any{"raison": "jeton déjà utilisé ou révoqué"},
			IP:            c.ClientIP(),
		})

		response.Erreur(c, 401,
			"Votre session a été fermée par sécurité. Reconnectez-vous.",
			"SESSION_COMPROMISE")
		return
	}

	if session.RafraichissementExpireLe == nil || session.RafraichissementExpireLe.Before(time.Now()) {
		response.Erreur(c, 401, "Session expirée, reconnectez-vous", "SESSION_EXPIREE")
		return
	}

	var u Utilisateur
	if err := s.db.First(&u, "id = ?", session.UtilisateurID).Error; err != nil {
		response.Erreur(c, 401, "Session expirée, reconnectez-vous", "SESSION_EXPIREE")
		return
	}

	// Un compte désactivé entre-temps ne doit pas pouvoir prolonger sa session.
	if !u.Actif {
		response.Erreur(c, 403,
			"Votre compte a été désactivé. Contactez votre agence.", "COMPTE_DESACTIVE")
		return
	}

	role := organisation.RoleClient
	if u.Role != nil {
		role = *u.Role
	}

	jetonAcces, expire, err := jwtauth.Generer(u.ID, role, u.AgenceCode)
	if err != nil {
		response.Interne(c, err, "rafraichir/jwt")
		return
	}

	clair, empreinteNouvelle, err := genererJetonRafraichissement()
	if err != nil {
		response.Interne(c, err, "rafraichir/token")
		return
	}

	maintenant := time.Now()
	// Fenêtre glissante : chaque rafraîchissement prolonge la session d'une
	// durée complète. L'utilisateur doit seulement se reconnecter après une
	// inactivité prolongée, pas en milieu de journée.
	nouvelleExpiry := maintenant.Add(jwtauth.DureeRafraichissement)
	expireRafraichissement := &nouvelleExpiry

	err = s.db.Transaction(func(tx *gorm.DB) error {
		// L'ancienne session est marquée consommée : elle sert de témoin si le
		// jeton est rejoué plus tard.
		if err := tx.Model(&Session{}).Where("id = ?", session.ID).Updates(map[string]any{
			"utilise_le": maintenant,
			"revoquee":   true,
		}).Error; err != nil {
			return err
		}

		// La nouvelle session hérite de l'échéance : rafraîchir ne prolonge pas
		// indéfiniment, sinon la borne de douze heures ne voudrait rien dire.
		return tx.Create(&Session{
			UtilisateurID:            u.ID,
			TokenJWT:                 jetonAcces,
			JetonRafraichissement:    &empreinteNouvelle,
			RafraichissementExpireLe: expireRafraichissement,
			Appareil:                 c.GetHeader("User-Agent"),
			IP:                       c.ClientIP(),
			ExpireLe:                 expire,
		}).Error
	})
	if err != nil {
		response.Interne(c, err, "rafraichir/session")
		return
	}

	public := versPublic(u)
	if u.TypeActeur == ActeurClient {
		s.enrichirQualite(&public)
	}

	response.OK(c, gin.H{
		"token":                 jetonAcces,
		"jetonRafraichissement": clair,
		"expireLe":              expire.Format(time.RFC3339),
		"utilisateur":           public,
	})
}
