-- ═══════════════════════════════════════════════════════════════════════════
--  MyMOFI — Initialisation de la base de données
--  MoneyLand Finances
--
--  À exécuter UNE SEULE FOIS par site (serveur tour d'agence ou siège).
--  Les tables sont ensuite créées par les ORM de chaque microservice :
--    Go       → GORM AutoMigrate
--    Node.js  → Prisma migrate
--    Python   → SQLAlchemy
--
--  Exécution :
--    psql -U postgres -p 5432 -f 00_bootstrap.sql
-- ═══════════════════════════════════════════════════════════════════════════

-- ── Base de données ────────────────────────────────────────────────────────
-- (à lancer depuis la base "postgres")

SELECT 'CREATE DATABASE mymofi ENCODING ''UTF8'''
WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'mymofi')\gexec

\connect mymofi

-- ── Extensions ─────────────────────────────────────────────────────────────
-- gen_random_uuid() pour les identifiants
CREATE EXTENSION IF NOT EXISTS pgcrypto;

-- ── Schémas — un par microservice ──────────────────────────────────────────
CREATE SCHEMA IF NOT EXISTS auth;          -- Service Auth         (Go)
CREATE SCHEMA IF NOT EXISTS comptes;       -- Service Comptes      (Go)
CREATE SCHEMA IF NOT EXISTS transactions;  -- Service Transactions (Go)
CREATE SCHEMA IF NOT EXISTS credits;       -- Service Crédits      (Go)
CREATE SCHEMA IF NOT EXISTS sync;          -- Service Sync         (Go)
CREATE SCHEMA IF NOT EXISTS cotisations;   -- Service Cotisations  (Node.js)
CREATE SCHEMA IF NOT EXISTS assurances;    -- Service Assurances   (Node.js)
CREATE SCHEMA IF NOT EXISTS preferences;   -- Service Config       (Node.js)
CREATE SCHEMA IF NOT EXISTS ia;            -- Service IA           (Python)

COMMENT ON SCHEMA auth         IS 'Identité et sessions — clients (code PIN) et personnel (mot de passe)';
COMMENT ON SCHEMA comptes      IS 'Clients, comptes bancaires et pièces justificatives KYC';
COMMENT ON SCHEMA transactions IS 'Dépôts, retraits, virements, mobile money';
COMMENT ON SCHEMA credits      IS 'Demandes, comités, crédits, échéanciers, garanties';
COMMENT ON SCHEMA sync         IS 'File de synchronisation inter-agences et journal d''audit';
COMMENT ON SCHEMA cotisations  IS 'Épargnes, collectes aladji, parts sociales, fonds, tontines';
COMMENT ON SCHEMA assurances   IS 'Produits partenaires, souscriptions, sinistres';
COMMENT ON SCHEMA preferences  IS 'Préférences utilisateur et configuration système';
COMMENT ON SCHEMA ia           IS 'Vérifications identité, OCR, scoring, détection fraude';

-- ── Utilisateurs applicatifs ───────────────────────────────────────────────
-- Un rôle par microservice : chacun ne voit que son schéma.
-- ⚠ Changer ces mots de passe avant toute mise en production.

DO $$
DECLARE
  services TEXT[] := ARRAY[
    'auth', 'comptes', 'transactions', 'credits', 'sync',
    'cotisations', 'assurances', 'preferences', 'ia'
  ];
  s TEXT;
BEGIN
  FOREACH s IN ARRAY services LOOP
    IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'mymofi_' || s) THEN
      EXECUTE format('CREATE ROLE %I LOGIN PASSWORD %L', 'mymofi_' || s, 'changeme_' || s);
    END IF;

    -- Droits sur son propre schéma
    EXECUTE format('GRANT USAGE, CREATE ON SCHEMA %I TO %I', s, 'mymofi_' || s);
    EXECUTE format(
      'ALTER DEFAULT PRIVILEGES IN SCHEMA %I GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO %I',
      s, 'mymofi_' || s
    );
    EXECUTE format(
      'ALTER DEFAULT PRIVILEGES IN SCHEMA %I GRANT USAGE, SELECT ON SEQUENCES TO %I',
      s, 'mymofi_' || s
    );
  END LOOP;
END $$;

-- ── Lectures inter-services autorisées ─────────────────────────────────────
-- Certains services doivent lire (jamais écrire) chez leurs voisins.

-- Transactions et Crédits lisent les comptes et les clients
GRANT USAGE ON SCHEMA comptes TO mymofi_transactions, mymofi_credits, mymofi_cotisations, mymofi_assurances, mymofi_ia;
ALTER DEFAULT PRIVILEGES IN SCHEMA comptes
  GRANT SELECT ON TABLES TO mymofi_transactions, mymofi_credits, mymofi_cotisations, mymofi_assurances, mymofi_ia;

-- Tous les services lisent les utilisateurs pour vérifier les identités
GRANT USAGE ON SCHEMA auth TO mymofi_comptes, mymofi_transactions, mymofi_credits,
  mymofi_cotisations, mymofi_assurances, mymofi_preferences, mymofi_ia, mymofi_sync;
ALTER DEFAULT PRIVILEGES IN SCHEMA auth
  GRANT SELECT ON TABLES TO mymofi_comptes, mymofi_transactions, mymofi_credits,
  mymofi_cotisations, mymofi_assurances, mymofi_preferences, mymofi_ia, mymofi_sync;

-- Tous les services écrivent dans la file de synchronisation et le journal d'audit
GRANT USAGE ON SCHEMA sync TO mymofi_auth, mymofi_comptes, mymofi_transactions,
  mymofi_credits, mymofi_cotisations, mymofi_assurances, mymofi_preferences, mymofi_ia;
ALTER DEFAULT PRIVILEGES IN SCHEMA sync
  GRANT SELECT, INSERT ON TABLES TO mymofi_auth, mymofi_comptes, mymofi_transactions,
  mymofi_credits, mymofi_cotisations, mymofi_assurances, mymofi_preferences, mymofi_ia;

-- Tous les services lisent la configuration système (seuils, taux)
GRANT USAGE ON SCHEMA preferences TO mymofi_auth, mymofi_comptes, mymofi_transactions,
  mymofi_credits, mymofi_cotisations, mymofi_assurances, mymofi_ia;
ALTER DEFAULT PRIVILEGES IN SCHEMA preferences
  GRANT SELECT ON TABLES TO mymofi_auth, mymofi_comptes, mymofi_transactions,
  mymofi_credits, mymofi_cotisations, mymofi_assurances, mymofi_ia;

-- Le service IA lit les demandes de crédit pour calculer les scores
GRANT USAGE ON SCHEMA credits TO mymofi_ia;
ALTER DEFAULT PRIVILEGES IN SCHEMA credits GRANT SELECT ON TABLES TO mymofi_ia;

-- Le service IA lit les transactions pour détecter les fraudes
GRANT USAGE ON SCHEMA transactions TO mymofi_ia;
ALTER DEFAULT PRIVILEGES IN SCHEMA transactions GRANT SELECT ON TABLES TO mymofi_ia;

-- Le service Crédits écrit le score IA sur la demande
GRANT USAGE ON SCHEMA ia TO mymofi_credits, mymofi_comptes;
ALTER DEFAULT PRIVILEGES IN SCHEMA ia GRANT SELECT ON TABLES TO mymofi_credits, mymofi_comptes;

-- ── Vérification ───────────────────────────────────────────────────────────
SELECT nspname AS schema_cree
FROM pg_namespace
WHERE nspname IN (
  'auth', 'comptes', 'transactions', 'credits', 'sync',
  'cotisations', 'assurances', 'preferences', 'ia'
)
ORDER BY nspname;
