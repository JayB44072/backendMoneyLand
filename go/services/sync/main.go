// Service Sync — résilience hors-ligne du réseau MoneyLand Finances.
//
// Aucun Kafka, aucun RabbitMQ : la table sync.queue_sync est la file d'attente
// (pattern Transactional Outbox). Chaque opération y est déposée dans la même
// transaction que l'écriture métier, ce qui rend impossible la perte d'une
// opération enregistrée localement, même si internet coupe au même instant.
package main

import (
	"log"
	"os"

	"github.com/gin-gonic/gin"

	"github.com/moneyland/mymofi/shared/audit"
	"github.com/moneyland/mymofi/shared/bdd"
	"github.com/moneyland/mymofi/shared/jwtauth"
	"github.com/moneyland/mymofi/shared/organisation"
	"github.com/moneyland/mymofi/shared/securite"
)

func main() {
	db := bdd.OuvrirOuPanic("sync")

	// Ce service possède le schéma sync : c'est lui qui crée ses tables.
	if err := db.AutoMigrate(
		&audit.QueueSync{}, &audit.JournalAudit{},
		&JournalSync{}, &ConfirmationOperation{},
	); err != nil {
		log.Fatalf("fatal: migration failed: %v", err)
	}

	agenceLocale := os.Getenv("MYMOFI_AGENCE")
	if agenceLocale == "" {
		agenceLocale = organisation.Siege().Code
	}
	if !organisation.CodeAgenceValide(agenceLocale) {
		log.Fatalf("fatal: unknown agency code %q", agenceLocale)
	}

	estSiege := agenceLocale == organisation.Siege().Code

	urlSiege := os.Getenv("MYMOFI_URL_SIEGE")
	if urlSiege == "" {
		urlSiege = "http://localhost:8085"
	}

	// Les deux sens de la consolidation : l'agence pousse vers le siège, le
	// siège applique ce qu'il reçoit. Chaque poste n'en active qu'un.
	pousseur := NouveauPousseur(db, agenceLocale, urlSiege, estSiege)
	pousseur.Demarrer()

	applicateur := NouvelApplicateur(db, agenceLocale, estSiege)
	applicateur.Demarrer()

	if os.Getenv("MYMOFI_ENV") == "production" {
		gin.SetMode(gin.ReleaseMode)
	}

	s := &Serveur{db: db, pousseur: pousseur, estSiege: estSiege}
	r := gin.New()
	r.Use(gin.Logger())

	// Reprise après panique, en-têtes défensifs, limitation de débit et
	// bornage du corps. Posé avant toute route.
	securite.Appliquer(r, securite.Options{RequetesParMinute: 300})

	r.GET("/sante", func(c *gin.Context) {
		c.JSON(200, gin.H{
			"service":  "sync",
			"statut":   "ok",
			"agence":   agenceLocale,
			"estSiege": estSiege,
		})
	})

	// Routes machine à machine — protégées par clé partagée sur le VPN,
	// jamais exposées aux applications par la Gateway.
	r.POST("/sync/reception", s.recevoir)
	r.POST("/sync/heartbeat", s.heartbeat)

	api := r.Group("/sync", jwtauth.Middleware())
	{
		api.GET("/etat", s.etat)
		api.GET("/file-attente", s.fileAttente)

		api.POST("/forcer", jwtauth.ExigerRole(
			organisation.RoleDirecteurAgence,
			organisation.RoleRepresentantDirecteur,
			organisation.RoleDirectionGenerale,
		), s.forcer)

		api.GET("/audit", jwtauth.ExigerRole(
			organisation.RoleDirecteurAgence,
			organisation.RoleDirectionGenerale,
		), s.journalAudit)
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8085"
	}

	log.Printf("sync service listening on :%s (agency %s)", port, agenceLocale)
	if err := r.Run(":" + port); err != nil {
		log.Fatalf("fatal: %v", err)
	}
}
