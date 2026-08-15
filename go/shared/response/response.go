// Package reponse normalise les réponses HTTP des microservices.
//
// Les messages d'erreur sont rédigés en français, pour l'utilisateur final :
// ils traversent la Gateway puis le processus main d'Electron et s'affichent
// tels quels dans l'application. Aucun jargon technique, aucune fuite de
// détail interne.
package response

import (
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
)

// CorpsErreur est le format que tout le système attend en cas d'échec.
type CorpsErreur struct {
	Message string `json:"message"`
	Code    string `json:"code"`
}

// OK renvoie 200 avec la charge utile.
func OK(c *gin.Context, donnees any) {
	c.JSON(http.StatusOK, donnees)
}

// Cree renvoie 201 après création d'une ressource.
func Cree(c *gin.Context, donnees any) {
	c.JSON(http.StatusCreated, donnees)
}

// Erreur renvoie un statut d'échec avec un message destiné à l'utilisateur.
func Erreur(c *gin.Context, statut int, message, code string) {
	c.JSON(statut, CorpsErreur{Message: message, Code: code})
}

// Invalide : la requête est mal formée ou viole une règle métier (400).
func Invalide(c *gin.Context, message, code string) {
	Erreur(c, http.StatusBadRequest, message, code)
}

// Introuvable : la ressource demandée n'existe pas (404).
func Introuvable(c *gin.Context, message string) {
	Erreur(c, http.StatusNotFound, message, "INTROUVABLE")
}

// Interne journalise le détail technique et ne renvoie qu'un message neutre.
// L'utilisateur n'a pas à connaître la structure de la base.
func Interne(c *gin.Context, err error, contexte string) {
	log.Printf("error [%s]: %v", contexte, err)
	Erreur(c, http.StatusInternalServerError,
		"Une erreur est survenue. Réessayez ou contactez le support.", "ERREUR_INTERNE")
}
