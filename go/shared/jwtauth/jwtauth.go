// Package jwtauth signe et vérifie les jetons d'accès, et fournit le
// middleware Gin qui protège les routes des microservices.
package jwtauth

import (
	"errors"
	"log"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/moneyland/mymofi/shared/organisation"
	"github.com/moneyland/mymofi/shared/response"
)

// DureeJeton : durée de vie du jeton d'accès.
//
// Trente minutes, et non une journée : un jeton volé sur un poste de guichet
// ou dans le stockage d'un téléphone ne doit pas ouvrir les comptes des
// sociétaires jusqu'au soir. La session, elle, tient la journée grâce au jeton
// de rafraîchissement — l'agent ne se reconnecte pas toutes les demi-heures.
const DureeJeton = 30 * time.Minute

// DureeRafraichissement borne la session complète : une journée de travail.
// Au-delà, il faut ressaisir son mot de passe ou son code PIN.
const DureeRafraichissement = 12 * time.Hour

// Claims transporte l'identité vérifiée de l'appelant. Le code agence vient
// d'ici et JAMAIS du corps de la requête : sinon un poste compromis pourrait
// agir au nom d'une autre agence.
type Claims struct {
	UtilisateurID uuid.UUID         `json:"uid"`
	Role          organisation.Role `json:"role"`
	AgenceCode    string            `json:"agence"`
	jwt.RegisteredClaims
}

func secret() []byte {
	s := os.Getenv("MYMOFI_JWT_SECRET")
	if s == "" {
		// En développement uniquement : permet de démarrer sans configuration.
		// En production, l'absence de secret doit empêcher le démarrage.
		if os.Getenv("MYMOFI_ENV") == "production" {
			log.Fatal("fatal: MYMOFI_JWT_SECRET is required in production")
		}
		return []byte("secret-de-developpement-a-ne-jamais-utiliser-en-production")
	}
	return []byte(s)
}

// Generer produit un jeton signé pour un utilisateur authentifié.
func Generer(utilisateurID uuid.UUID, role organisation.Role, agenceCode string) (string, time.Time, error) {
	expire := time.Now().Add(DureeJeton)

	jeton := jwt.NewWithClaims(jwt.SigningMethodHS256, Claims{
		UtilisateurID: utilisateurID,
		Role:          role,
		AgenceCode:    agenceCode,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   utilisateurID.String(),
			Issuer:    organisation.AppNom,
			IssuedAt:  jwt.NewNumericDate(time.Now()),
			ExpiresAt: jwt.NewNumericDate(expire),
		},
	})

	signe, err := jeton.SignedString(secret())
	if err != nil {
		return "", time.Time{}, err
	}
	return signe, expire, nil
}

// Verifier valide la signature et l'expiration d'un jeton.
func Verifier(jetonBrut string) (*Claims, error) {
	claims := &Claims{}

	jeton, err := jwt.ParseWithClaims(jetonBrut, claims, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.New("méthode de signature inattendue")
		}
		return secret(), nil
	})
	if err != nil {
		return nil, err
	}
	if !jeton.Valid {
		return nil, errors.New("jeton invalide")
	}
	return claims, nil
}

// Clés de contexte Gin.
const (
	CleClaims = "mymofi_claims"
)

// Middleware refuse toute requête sans jeton valide et dépose les claims dans
// le contexte pour les handlers.
func Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		entete := c.GetHeader("Authorization")
		if entete == "" || !strings.HasPrefix(entete, "Bearer ") {
			response.Erreur(c, 401, "Authentification requise", "NON_AUTHENTIFIE")
			c.Abort()
			return
		}

		claims, err := Verifier(strings.TrimPrefix(entete, "Bearer "))
		if err != nil {
			response.Erreur(c, 401, "Session expirée, veuillez vous reconnecter", "SESSION_EXPIREE")
			c.Abort()
			return
		}

		c.Set(CleClaims, claims)
		c.Next()
	}
}

// ClaimsDe récupère l'identité vérifiée déposée par le middleware.
func ClaimsDe(c *gin.Context) *Claims {
	v, ok := c.Get(CleClaims)
	if !ok {
		return nil
	}
	claims, ok := v.(*Claims)
	if !ok {
		return nil
	}
	return claims
}

// ExigerRole n'autorise que les rôles listés. À poser après Middleware().
func ExigerRole(roles ...organisation.Role) gin.HandlerFunc {
	autorises := make(map[organisation.Role]bool, len(roles))
	for _, r := range roles {
		autorises[r] = true
	}

	return func(c *gin.Context) {
		claims := ClaimsDe(c)
		if claims == nil || !autorises[claims.Role] {
			response.Erreur(c, 403, "Action non autorisée pour votre rôle", "NON_AUTORISE")
			c.Abort()
			return
		}
		c.Next()
	}
}
