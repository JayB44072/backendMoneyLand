-- =============================================================================
-- MyMOFI — Index de performance
-- =============================================================================
-- À exécuter APRÈS le premier démarrage des services : les ORM créent les
-- tables, ce fichier ajoute les index composites qu'ils ne savent pas déduire.
--
-- Chaque index correspond à une requête réellement présente dans le code. Un
-- index inutile coûte à chaque écriture sans jamais servir en lecture.
--
--   psql -U postgres -d mymofi -f db/10_indexes.sql
--
-- Idempotent : réexécutable sans risque.
-- =============================================================================

\set ON_ERROR_STOP on

-- ─── auth ────────────────────────────────────────────────────────────────────

-- Connexion par email : le service Auth cherche en minuscules.
CREATE INDEX IF NOT EXISTS idx_utilisateurs_email_lower
  ON auth.utilisateurs (LOWER(email))
  WHERE email IS NOT NULL;

-- Liste du personnel d'une agence, écran Administration.
CREATE INDEX IF NOT EXISTS idx_utilisateurs_agence_role
  ON auth.utilisateurs (agence_code, role)
  WHERE type_acteur = 'personnel';

-- Purge des sessions expirées.
CREATE INDEX IF NOT EXISTS idx_sessions_expire
  ON auth.sessions (expire_le);

-- ─── comptes ─────────────────────────────────────────────────────────────────

-- Recherche client par nom : insensible à la casse et aux accents.
-- unaccent() rend « Ngo Bell » trouvable en tapant « ngo bell ».
CREATE EXTENSION IF NOT EXISTS unaccent;
CREATE EXTENSION IF NOT EXISTS pg_trgm;

CREATE INDEX IF NOT EXISTS idx_clients_recherche
  ON comptes.clients
  USING gin ((LOWER(prenom || ' ' || nom || ' ' || numero_membre || ' ' || telephone)) gin_trgm_ops);

-- Liste des clients d'une agence, triée par nom.
CREATE INDEX IF NOT EXISTS idx_clients_agence_nom
  ON comptes.clients (agence_rattachement, nom, prenom);

-- Comptes actifs d'un client : requête la plus fréquente de tout le système.
CREATE INDEX IF NOT EXISTS idx_comptes_client_actif
  ON comptes.comptes_bancaires (client_id)
  WHERE statut = 'actif';

-- Dossiers en attente de validation, écran du chef d'agence.
CREATE INDEX IF NOT EXISTS idx_comptes_attente_agence
  ON comptes.comptes_bancaires (agence_code, created_at)
  WHERE statut = 'en_attente';

-- Pièces non validées d'un dossier.
CREATE INDEX IF NOT EXISTS idx_documents_compte_attente
  ON comptes.documents_kyc (compte_id)
  WHERE valide = false;

-- ─── transactions ────────────────────────────────────────────────────────────

-- Relevé d'un compte : le tri descendant évite un tri en mémoire.
CREATE INDEX IF NOT EXISTS idx_transactions_compte_date
  ON transactions.transactions (compte_id, created_at DESC);

-- File de validation de la Direction Générale.
CREATE INDEX IF NOT EXISTS idx_transactions_attente_dg
  ON transactions.transactions (created_at)
  WHERE statut = 'en_attente_validation';

-- Activité du jour par agence, alimente le tableau de bord.
CREATE INDEX IF NOT EXISTS idx_transactions_agence_date
  ON transactions.transactions (agence_code, created_at DESC)
  WHERE statut = 'confirme';

-- Détection de fraude : opérations récentes d'un compte.
CREATE INDEX IF NOT EXISTS idx_transactions_compte_recentes
  ON transactions.transactions (compte_id, created_at DESC, type);

-- Reprise de synchronisation.
CREATE INDEX IF NOT EXISTS idx_transactions_non_syncees
  ON transactions.transactions (agence_code, created_at)
  WHERE synced_at IS NULL;

-- ─── credits ─────────────────────────────────────────────────────────────────

-- Dossiers soumis au comité, par agence.
CREATE INDEX IF NOT EXISTS idx_demandes_comite
  ON credits.demandes_credit (statut, comite_competent, created_at);

CREATE INDEX IF NOT EXISTS idx_demandes_client_statut
  ON credits.demandes_credit (client_id, statut);

-- Crédits en cours d'un client.
CREATE INDEX IF NOT EXISTS idx_credits_client_actif
  ON credits.credits (client_id)
  WHERE statut IN ('actif', 'en_retard');

-- Relances : échéances dépassées non soldées.
CREATE INDEX IF NOT EXISTS idx_echeances_retard
  ON credits.echeances (date_echeance)
  WHERE statut IN ('a_venir', 'partiellement_paye');

CREATE INDEX IF NOT EXISTS idx_echeances_credit_numero
  ON credits.echeances (credit_id, numero);

-- Un membre ne vote qu'une fois par dossier.
CREATE UNIQUE INDEX IF NOT EXISTS idx_votes_unique
  ON credits.votes_comite (demande_id, membre_id);

-- ─── cotisations ─────────────────────────────────────────────────────────────

-- Tournée du jour d'un agent de collecte.
CREATE INDEX IF NOT EXISTS idx_collectes_agent_date
  ON cotisations.collectes (agent_id, date_collecte DESC);

-- Collectes à valider en caisse.
CREATE INDEX IF NOT EXISTS idx_collectes_attente
  ON cotisations.collectes (agence_code, date_collecte DESC)
  WHERE statut = 'collectee';

-- Une seule collecte par plan et par jour.
CREATE UNIQUE INDEX IF NOT EXISTS idx_collectes_plan_jour
  ON cotisations.collectes (plan_id, date_collecte)
  WHERE statut <> 'annulee';

CREATE INDEX IF NOT EXISTS idx_plans_collecte_agent
  ON cotisations.plans_collecte (agent_id)
  WHERE actif = true;

CREATE INDEX IF NOT EXISTS idx_epargne_client_actif
  ON cotisations.plans_epargne (client_id)
  WHERE statut = 'actif';

-- Dernier mouvement d'un plan d'épargne : sert à reconstituer le solde.
CREATE INDEX IF NOT EXISTS idx_operations_epargne_plan
  ON cotisations.operations_epargne (plan_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_parts_client_actif
  ON cotisations.souscriptions_parts (client_id)
  WHERE statut = 'actif';

CREATE INDEX IF NOT EXISTS idx_fonds_demandes_statut
  ON cotisations.demandes_fonds (statut, created_at DESC);

-- ─── assurances ──────────────────────────────────────────────────────────────

CREATE INDEX IF NOT EXISTS idx_souscriptions_client_active
  ON assurances.souscriptions_assurance (client_id)
  WHERE statut = 'active';

-- Contrats arrivant à échéance, pour les relances de renouvellement.
CREATE INDEX IF NOT EXISTS idx_souscriptions_echeance
  ON assurances.souscriptions_assurance (date_fin)
  WHERE statut = 'active';

CREATE INDEX IF NOT EXISTS idx_sinistres_statut
  ON assurances.sinistres (statut, created_at DESC);

-- ─── sync ────────────────────────────────────────────────────────────────────

-- Vidage de la file : c'est la requête du service Sync toutes les 30 secondes.
CREATE INDEX IF NOT EXISTS idx_queue_a_envoyer
  ON sync.queue_sync (created_at)
  WHERE statut IN ('en_attente', 'echec');

CREATE INDEX IF NOT EXISTS idx_queue_agence_statut
  ON sync.queue_sync (agence_source, statut);

-- Consultation du journal d'audit par la DG.
CREATE INDEX IF NOT EXISTS idx_audit_agence_date
  ON sync.journal_audit (agence_code, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_audit_utilisateur_date
  ON sync.journal_audit (utilisateur_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_audit_action
  ON sync.journal_audit (action, created_at DESC);

-- ─── ia ──────────────────────────────────────────────────────────────────────

CREATE INDEX IF NOT EXISTS idx_alertes_non_traitees
  ON ia.alertes_fraude (agence_code, score_risque DESC)
  WHERE traitee = false;

CREATE INDEX IF NOT EXISTS idx_scores_demande
  ON ia.scores_credit_ia (demande_id);

-- =============================================================================
-- Statistiques
-- =============================================================================
-- Le planificateur choisit mal ses plans tant qu'il n'a pas d'échantillon.

ANALYZE;

\echo 'Index créés.'
