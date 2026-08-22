// Service Transactions — dépôts, retraits, virements.
//
// Service le plus critique du système : toute écriture de solde se fait dans
// une transaction ACID avec verrou SELECT ... FOR UPDATE sur le compte.
package main

import (
	"log"
	"os"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/moneyland/mymofi/shared/bdd"
	"github.com/moneyland/mymofi/shared/idempotence"
	"github.com/moneyland/mymofi/shared/jwtauth"
	"github.com/moneyland/mymofi/shared/organisation"
	"github.com/moneyland/mymofi/shared/securite"
)

func main() {
	db := bdd.OuvrirOuPanic("transactions")

	if err := db.AutoMigrate(
		&Transaction{}, &Caisse{}, &SessionCaisse{},
		&CoffreAgence{}, &MouvementCoffre{}, &DemandeApprovisionnement{},
	); err != nil {
		log.Fatalf("fatal: migration failed: %v", err)
	}

	// Chaque agence démarre avec sa dotation. Sans coffre, aucun retrait ne
	// pourrait être servi : c'est un prérequis au démarrage, pas une option.
	if err := initialiserCoffres(db); err != nil {
		log.Fatalf("fatal: vault seeding failed: %v", err)
	}
	if err := idempotence.Migrer(db); err != nil {
		log.Fatalf("fatal: idempotency migration failed: %v", err)
	}
	idempotence.DemarrerPurge(db)

	if os.Getenv("MYMOFI_ENV") == "production" {
		gin.SetMode(gin.ReleaseMode)
	}

	s := &Serveur{db: db}
	r := gin.New()
	r.Use(gin.Logger())

	// Reprise après panique, en-têtes défensifs, limitation de débit et
	// bornage du corps. Posé avant toute route.
	securite.Appliquer(r, securite.Options{RequetesParMinute: 240})

	r.GET("/sante", func(c *gin.Context) {
		c.JSON(200, gin.H{"service": "transactions", "statut": "ok"})
	})

	// Mouvements initiés par un autre service, sans session d'utilisateur.
	// Jamais exposé par la Gateway, qui refuse tout chemin « /interne ».
	interne := r.Group("/interne", secretInterne())
	{
		interne.POST("/mouvements/credit", s.crediterInterne)
		interne.POST("/mouvements/debit", s.debiterInterne)
		interne.POST("/coffres/:agenceCode/produit", s.crediterCoffreProduit)
	}

	api := r.Group("/transactions", jwtauth.Middleware())
	{
		// Le client effectue lui-même ses dépôts, retraits et virements
		// Mobile Money depuis le mobile ; le personnel les saisit au guichet.
		// L'appartenance du compte est vérifiée dans chaque handler.
		operations := jwtauth.ExigerRole(
			organisation.RoleClient,
			organisation.RoleCaissiere,
			organisation.RoleDirecteurAgence,
			organisation.RoleRepresentantDirecteur,
			organisation.RoleDirectionGenerale,
		)

		// Toute écriture d'argent passe par le contrôle d'idempotence : une
		// requête rejouée après une coupure ne doit produire qu'un seul
		// mouvement. La clé vient de l'en-tête Idempotency-Key.
		idem := idempotence.Middleware(db, func(c *gin.Context) idempotence.Identite {
			claims := jwtauth.ClaimsDe(c)
			return idempotence.Identite{
				UtilisateurID: claims.UtilisateurID,
				AgenceCode:    claims.AgenceCode,
			}
		})

		api.POST("/depot", operations, idem, s.depot)
		api.POST("/retrait", operations, idem, s.retrait)
		api.POST("/virement", operations, idem, s.virement)

		// La validation des gros retraits est réservée à la Direction Générale.
		dg := jwtauth.ExigerRole(organisation.RoleDirectionGenerale)
		api.GET("/en-attente-validation", dg, s.enAttenteValidation)
		api.POST("/:id/validation", dg, s.validerRetrait)

		api.GET("", s.lister)

		// Déclaré après les chemins fixes : sans quoi « /en-attente-validation »
		// serait capté comme un identifiant.
		api.GET("/:id", s.detail)
	}

	// ── Trésorerie ────────────────────────────────────────────────────────
	// Le coffre d'agence est la référence de liquidités du site : c'est lui
	// qui sert les retraits et les décaissements de crédit.
	tresorerie := r.Group("/tresorerie", jwtauth.Middleware())
	{
		consultation := jwtauth.ExigerRole(
			organisation.RoleCaissiere,
			organisation.RoleGuichetiere,
			organisation.RoleDirecteurAgence,
			organisation.RoleRepresentantDirecteur,
			organisation.RoleDirectionGenerale,
		)
		tresorerie.GET("/coffre", consultation, s.etatCoffre)
		tresorerie.GET("/mouvements", consultation, s.mouvementsCoffre)
		tresorerie.GET("/demandes", consultation, s.listerDemandesAppro)

		// Vue réseau et arbitrage des fonds : la Direction Générale, ou son
		// représentant lorsqu'elle est absente.
		siege := exigerArbitreTresorerie()
		tresorerie.GET("/coffres", siege, s.listerCoffres)
		tresorerie.POST("/demandes/:id/traitement", siege, s.traiterDemandeAppro)
		tresorerie.POST("/coffres/:agenceCode/ajustement", siege, s.ajusterCoffre)
	}

	// ── Caisses ───────────────────────────────────────────────────────────
	// Chaque caissière tient sa propre caisse : elle l'ouvre le matin en
	// déclarant son fond, y encaisse la journée, puis l'arrête après comptage.
	caisses := r.Group("/caisses", jwtauth.Middleware())
	{
		caissiere := jwtauth.ExigerRole(organisation.RoleCaissiere)
		caisses.GET("/ma-caisse", caissiere, s.maCaisse)
		caisses.POST("/ouverture", caissiere, s.ouvrirCaisse)
		caisses.POST("/arrete", caissiere, s.arreterCaisse)

		// Le chef d'agence contrôle les arrêtés de ses caissières.
		controle := jwtauth.ExigerRole(
			organisation.RoleDirecteurAgence,
			organisation.RoleRepresentantDirecteur,
			organisation.RoleDirectionGenerale,
		)
		caisses.GET("/a-controler", controle, s.sessionsAControler)
		caisses.GET("/historique", controle, s.historiqueCaisses)
		caisses.POST("/:id/validation", controle, s.validerSession)
		caisses.GET("", controle, s.listerCaisses)
		caisses.POST("", jwtauth.ExigerRole(
			organisation.RoleDirecteurAgence,
			organisation.RoleDirectionGenerale,
		), s.creerCaisse)
	}

	// Filet de sécurité : les opérations gelées repartent normalement dès
	// l'approvisionnement ou le dépôt qui renfloue le coffre. Ce balayage
	// rattrape les cas où les fonds sont arrivés autrement — ajustement
	// d'inventaire, reprise après une coupure du service — pour qu'aucun
	// client ne reste en attente d'un déclencheur qui n'est jamais venu.
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			for _, agence := range organisation.Agences {
				s.rejouerOperationsGelees(agence.Code)
			}
		}
	}()

	port := os.Getenv("PORT")
	if port == "" {
		port = "8083"
	}

	log.Printf("transactions service listening on :%s", port)
	if err := r.Run(":" + port); err != nil {
		log.Fatalf("fatal: %v", err)
	}
}
