// Package bdd ouvre la connexion PostgreSQL d'un microservice, cantonnée à son
// propre schéma via search_path.
package bdd

import (
	"fmt"
	"log"
	"os"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

// Config décrit la connexion d'un service à son schéma.
type Config struct {
	Hote        string
	Port        string
	Utilisateur string
	MotDePasse  string
	Base        string
	Schema      string
}

// DepuisEnv construit la configuration à partir des variables d'environnement,
// avec des valeurs par défaut adaptées au poste de développement local.
func DepuisEnv(schemaService string) Config {
	return Config{
		Hote:        env("PGHOST", "localhost"),
		Port:        env("PGPORT", "5432"),
		Utilisateur: env("PGUSER", "postgres"),
		MotDePasse:  env("PGPASSWORD", "postgres"),
		Base:        env("PGDATABASE", "mymofi"),
		Schema:      schemaService,
	}
}

func env(cle, defaut string) string {
	if v := os.Getenv(cle); v != "" {
		return v
	}
	return defaut
}

// Ouvrir établit la connexion et vérifie qu'elle répond. Le search_path
// enferme le service dans son schéma : il ne peut pas écrire chez un voisin
// par accident.
func Ouvrir(c Config) (*gorm.DB, error) {
	dsn := fmt.Sprintf(
		"host=%s port=%s user=%s password=%s dbname=%s sslmode=disable search_path=%s TimeZone=Africa/Douala",
		c.Hote, c.Port, c.Utilisateur, c.MotDePasse, c.Base, c.Schema,
	)

	niveau := logger.Warn
	if os.Getenv("MYMOFI_DEBUG_SQL") == "1" {
		niveau = logger.Info
	}

	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(niveau),
		NamingStrategy: schema.NamingStrategy{
			TablePrefix:   c.Schema + ".",
			SingularTable: false,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("connexion à la base impossible : %w", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("accès au pool de connexions impossible : %w", err)
	}

	// Un serveur tour d'agence n'a pas besoin d'un pool immense.
	sqlDB.SetMaxOpenConns(25)
	sqlDB.SetMaxIdleConns(5)
	sqlDB.SetConnMaxLifetime(time.Hour)

	if err := sqlDB.Ping(); err != nil {
		return nil, fmt.Errorf("la base ne répond pas : %w", err)
	}

	log.Printf("connected to postgres %s:%s/%s (schema %s)", c.Hote, c.Port, c.Base, c.Schema)
	return db, nil
}

// OuvrirOuPanic est la variante utilisée au démarrage d'un service : sans base,
// le service n'a aucune raison de tourner.
func OuvrirOuPanic(schemaService string) *gorm.DB {
	db, err := Ouvrir(DepuisEnv(schemaService))
	if err != nil {
		log.Fatalf("fatal: %v", err)
	}
	return db
}
