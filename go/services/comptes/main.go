// Service Comptes — clients, comptes bancaires et pièces justificatives KYC.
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
	db := bdd.OuvrirOuPanic("comptes")

	if err := db.AutoMigrate(
		&Client{}, &CompteBancaire{}, &DocumentKyc{},
		&MembreAssociation{}, &DirigeantEntreprise{},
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
		c.JSON(200, gin.H{"service": "comptes", "statut": "ok"})
	})

	// Route interne, réservée aux autres microservices (jamais exposée par la
	// Gateway aux applications).
	r.GET("/interne/comptes/:id", s.compteInterne)

	api := r.Group("/", jwtauth.Middleware())
	{
		comptes := api.Group("/comptes")
		{
			// Un client soumet sa demande depuis le mobile ; la guichetière
			// saisit celles des clients venus en agence.
			comptes.POST("/ouverture", jwtauth.ExigerRole(
				organisation.RoleClient,
				organisation.RoleGuichetiere,
				organisation.RoleDirecteurAgence,
				organisation.RoleRepresentantDirecteur,
				organisation.RoleDirectionGenerale,
			), s.ouvrirCompte)

			// File du guichet et file du chef : même handler, filtré par
			// ?etape= — voir dossiersEnAttente.
			comptes.GET("/en-attente-validation", jwtauth.ExigerRole(
				organisation.RoleGuichetiere,
				organisation.RoleDirecteurAgence,
				organisation.RoleRepresentantDirecteur,
				organisation.RoleDirectionGenerale,
			), s.dossiersEnAttente)

			// Étape 1 du circuit : la guichetière vérifie puis transmet.
			comptes.POST("/:id/transmission", jwtauth.ExigerRole(
				organisation.RoleGuichetiere,
				organisation.RoleDirecteurAgence,
				organisation.RoleRepresentantDirecteur,
			), s.transmettreDossier)

			// Étape 2 : seul le chef d'agence (ou la DG) tranche.
			comptes.POST("/:id/validation", jwtauth.ExigerRole(
				organisation.RoleDirecteurAgence,
				organisation.RoleRepresentantDirecteur,
				organisation.RoleDirectionGenerale,
			), s.validerCompte)

			comptes.POST("/:id/suspension", jwtauth.ExigerRole(
				organisation.RoleDirecteurAgence,
				organisation.RoleDirectionGenerale,
			), s.suspendreCompte)

			// La guichetière contrôle les pièces une à une au guichet.
			comptes.PATCH("/documents/:id", jwtauth.ExigerRole(
				organisation.RoleGuichetiere,
				organisation.RoleDirecteurAgence,
				organisation.RoleRepresentantDirecteur,
				organisation.RoleDirectionGenerale,
			), s.validerDocument)

			comptes.POST("/documents", s.deposerDocument)
			comptes.GET("", s.listerComptes)
			comptes.GET("/:id", s.detailCompte)
		}

		clients := api.Group("/clients")
		{
			clients.GET("/recherche", s.rechercherClients)
			clients.GET("/:id", s.detailClient)
		}
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8082"
	}

	log.Printf("comptes service listening on :%s", port)
	if err := r.Run(":" + port); err != nil {
		log.Fatalf("fatal: %v", err)
	}
}
