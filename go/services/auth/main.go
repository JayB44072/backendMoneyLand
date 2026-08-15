// Service Auth — identité et sessions de MyMOFI.
//
// Deux populations distinctes :
//   - clients   : code PIN uniquement, depuis l'app mobile
//   - personnel : mot de passe, depuis l'app desktop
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
	db := bdd.OuvrirOuPanic("auth")

	// GORM crée les tables du schéma auth. La file de synchronisation et le
	// journal d'audit vivent dans le schéma sync, créé par le service Sync.
	if err := db.AutoMigrate(&Utilisateur{}, &Session{}, &TokenReinitialisation{}); err != nil {
		log.Fatalf("fatal: migration failed: %v", err)
	}
	if err := db.AutoMigrate(&audit.JournalAudit{}, &audit.QueueSync{}); err != nil {
		log.Printf("warning: sync schema tables not created here: %v", err)
	}

	if os.Getenv("MYMOFI_ENV") == "production" {
		gin.SetMode(gin.ReleaseMode)
	}

	s := &Serveur{db: db}
	r := gin.New()
	r.Use(gin.Logger())

	// Reprise après panique, en-têtes défensifs, limitation de débit et
	// bornage du corps. Posé avant toute route.
	securite.Appliquer(r, securite.Options{RequetesParMinute: 120})

	// Endpoint interne service-à-service — aucun JWT, secret partagé uniquement.
	r.GET("/interne/ids-chefs-agence", s.listeIDsChefAgenceInterne)

	r.GET("/sante", func(c *gin.Context) {
		c.JSON(200, gin.H{"service": "auth", "statut": "ok"})
	})

	// Routes publiques — ce sont elles qui délivrent les jetons.
	pub := r.Group("/auth")
	{
		pub.POST("/connexion-personnel", s.connexionPersonnel)
		pub.POST("/connexion-client", s.connexionClient)
		pub.POST("/inscription-client", s.inscriptionClient)

		// Route publique : le jeton d'accès a précisément expiré, l'appelant ne
		// peut donc pas s'authentifier avec. C'est le jeton de rafraîchissement
		// lui-même qui fait foi.
		pub.POST("/rafraichir", s.rafraichir)
	}

	// Routes authentifiées.
	priv := r.Group("/auth", jwtauth.Middleware())
	{
		priv.POST("/deconnexion", s.deconnexion)
		priv.GET("/moi", s.moi)
		priv.POST("/verifier-mot-de-passe", s.verifierMotDePasse)

		// Révélation du code PIN d'un client : Direction Générale seule, et
		// seulement après avoir ressaisi son propre mot de passe.
		priv.POST("/clients/:id/code-pin", jwtauth.ExigerRole(
			organisation.RoleDirectionGenerale,
		), s.revelerCodePin)

		// Gestion du personnel : DG et chefs d'agence uniquement.
		gestion := priv.Group("/personnel", jwtauth.ExigerRole(
			organisation.RoleDirectionGenerale,
			organisation.RoleDirecteurAgence,
			organisation.RoleRepresentantDirecteur,
		))
		{
			gestion.GET("", s.listerPersonnel)
			gestion.POST("", s.creerPersonnel)
			gestion.PATCH("/:id", s.modifierStatutPersonnel)
			gestion.PUT("/:id", s.modifierPersonnel)
			gestion.DELETE("/:id", s.supprimerPersonnel)
			gestion.POST("/:id/blocage", s.bloquerPersonnel)
		}
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8081"
	}

	log.Printf("auth service listening on :%s", port)
	if err := r.Run(":" + port); err != nil {
		log.Fatalf("fatal: %v", err)
	}
}
