// Service Crédits — demandes, comités, échéanciers, remboursements.
//
// Les crédits jusqu'au seuil relèvent du comité d'agence, au-delà du comité
// général (Direction Générale + Conseil d'Administration).
package main

import (
	"log"
	"os"

	"github.com/gin-gonic/gin"

	"github.com/moneyland/mymofi/shared/bdd"
	"github.com/moneyland/mymofi/shared/jwtauth"
	"github.com/moneyland/mymofi/shared/organisation"
	"github.com/moneyland/mymofi/shared/securite"
)

func main() {
	db := bdd.OuvrirOuPanic("credits")

	if err := db.AutoMigrate(
		&DemandeCredit{}, &VoteComite{}, &Credit{}, &Echeance{}, &GarantieCredit{},
	); err != nil {
		log.Fatalf("fatal: migration failed: %v", err)
	}

	if os.Getenv("MYMOFI_ENV") == "production" {
		gin.SetMode(gin.ReleaseMode)
	}

	s := &Serveur{db: db}
	r := gin.New()
	r.Use(gin.Logger())

	// Reprise après panique, en-têtes défensifs, limitation de débit et
	// bornage du corps. Posé avant toute route.
	securite.Appliquer(r, securite.Options{RequetesParMinute: 300})

	r.GET("/sante", func(c *gin.Context) {
		c.JSON(200, gin.H{"service": "credits", "statut": "ok"})
	})

	// Route interne : le service IA (Python) y dépose son score de risque.
	r.PATCH("/interne/demandes/:id/score-ia", s.majScoreIa)

	api := r.Group("/credits", jwtauth.Middleware())
	{
		api.GET("/simulation", s.simuler)

		api.POST("/demandes", jwtauth.ExigerRole(
			organisation.RoleGuichetiere,
			organisation.RoleDirecteurAgence,
			organisation.RoleRepresentantDirecteur,
			organisation.RoleDirectionGenerale,
		), s.soumettreDemande)

		api.GET("/demandes", s.listerDemandes)
		api.GET("/demandes/:id", s.detailDemande)

		api.POST("/demandes/:id/vote", jwtauth.ExigerRole(
			organisation.RoleComiteCreditAgence,
			organisation.RoleComiteCreditGeneral,
			organisation.RoleDirecteurAgence,
			organisation.RoleRepresentantDirecteur,
			organisation.RoleDirectionGenerale,
		), s.voter)

		api.GET("", s.listerCredits)
		api.GET("/:id/echeancier", s.echeancier)

		api.POST("/:id/remboursements", jwtauth.ExigerRole(
			organisation.RoleCaissiere,
			organisation.RoleDirecteurAgence,
			organisation.RoleRepresentantDirecteur,
			organisation.RoleDirectionGenerale,
		), s.enregistrerRemboursement)
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8084"
	}

	log.Printf("credits service listening on :%s", port)
	if err := r.Run(":" + port); err != nil {
		log.Fatalf("fatal: %v", err)
	}
}
