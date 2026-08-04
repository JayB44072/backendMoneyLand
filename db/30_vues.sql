-- =============================================================================
-- MyMOFI — Vues d'agrégation
-- =============================================================================
-- Chaque vue remplace plusieurs allers-retours applicatifs. Le tableau de bord
-- faisait 8 requêtes ; il en fait maintenant une.
--
--   psql -U postgres -d mymofi -f db/30_vues.sql
-- =============================================================================

\set ON_ERROR_STOP on

-- =============================================================================
-- Tableau de bord par agence
-- =============================================================================

CREATE OR REPLACE VIEW comptes.v_tableau_bord AS
SELECT
  a.agence_code,

  COALESCE(a.solde_total, 0)          AS solde_total_agence,
  COALESCE(a.nombre_comptes, 0)       AS nombre_comptes,
  COALESCE(a.comptes_en_attente, 0)   AS comptes_en_attente,
  COALESCE(cl.nombre_clients, 0)      AS nombre_clients,

  COALESCE(t.transactions_jour, 0)    AS transactions_jour,
  COALESCE(t.montant_jour, 0)         AS montant_transactions_jour,
  COALESCE(t.depots_jour, 0)          AS depots_jour,
  COALESCE(t.retraits_jour, 0)        AS retraits_jour,

  COALESCE(dg.retraits_attente_dg, 0) AS retraits_en_attente_dg,
  COALESCE(cr.credits_en_comite, 0)   AS credits_en_attente,
  COALESCE(cr.credits_en_retard, 0)   AS credits_en_retard,
  COALESCE(co.collectes_attente, 0)   AS collectes_en_attente

FROM (
  SELECT agence_code,
         SUM(solde) FILTER (WHERE statut = 'actif')      AS solde_total,
         COUNT(*)   FILTER (WHERE statut = 'actif')      AS nombre_comptes,
         COUNT(*)   FILTER (WHERE statut = 'en_attente') AS comptes_en_attente
    FROM comptes.comptes_bancaires
   GROUP BY agence_code
) a

LEFT JOIN (
  SELECT agence_rattachement AS agence_code, COUNT(*) AS nombre_clients
    FROM comptes.clients
   GROUP BY agence_rattachement
) cl ON cl.agence_code = a.agence_code

LEFT JOIN (
  SELECT agence_code,
         COUNT(*)                                                    AS transactions_jour,
         SUM(montant)                                                AS montant_jour,
         SUM(montant) FILTER (WHERE type LIKE 'depot%')              AS depots_jour,
         SUM(montant) FILTER (WHERE type LIKE 'retrait%')            AS retraits_jour
    FROM transactions.transactions
   WHERE statut = 'confirme'
     AND created_at >= CURRENT_DATE
   GROUP BY agence_code
) t ON t.agence_code = a.agence_code

LEFT JOIN (
  SELECT agence_code, COUNT(*) AS retraits_attente_dg
    FROM transactions.transactions
   WHERE statut = 'en_attente_validation'
   GROUP BY agence_code
) dg ON dg.agence_code = a.agence_code

LEFT JOIN (
  SELECT d.agence_code,
         COUNT(*) FILTER (
           WHERE d.statut IN ('en_comite_agence', 'en_comite_general')
         ) AS credits_en_comite,
         (SELECT COUNT(*) FROM credits.credits c
           WHERE c.agence_code = d.agence_code AND c.statut = 'en_retard'
         ) AS credits_en_retard
    FROM credits.demandes_credit d
   GROUP BY d.agence_code
) cr ON cr.agence_code = a.agence_code

LEFT JOIN (
  SELECT agence_code, COUNT(*) AS collectes_attente
    FROM cotisations.collectes
   WHERE statut = 'collectee'
   GROUP BY agence_code
) co ON co.agence_code = a.agence_code;

COMMENT ON VIEW comptes.v_tableau_bord IS
  'Indicateurs du jour par agence. Remplace les 8 requêtes du service Rapports.';

-- =============================================================================
-- Situation complète d'un client
-- =============================================================================

CREATE OR REPLACE VIEW comptes.v_situation_client AS
SELECT
  cl.id                                   AS client_id,
  cl.numero_membre,
  cl.prenom || ' ' || cl.nom              AS nom_complet,
  cl.telephone,
  cl.email,
  cl.agence_rattachement,
  cl.verifie_ia,
  cl.created_at                           AS client_depuis,

  COALESCE(cp.nombre_comptes, 0)          AS nombre_comptes,
  COALESCE(cp.solde_total, 0)             AS solde_total,

  COALESCE(cr.credits_actifs, 0)          AS credits_actifs,
  COALESCE(cr.reste_du, 0)                AS credits_reste_du,
  COALESCE(cr.incidents, 0)               AS credits_incidents,

  COALESCE(pa.total_parts, 0)             AS parts_sociales,
  COALESCE(pa.montant_parts, 0)           AS montant_parts,
  -- Seuil de la plaquette : 14 000 FCFA pour devenir membre à part entière.
  (COALESCE(pa.montant_parts, 0) >= 14000) AS membre_complet,

  COALESCE(ep.plans_epargne, 0)           AS plans_epargne,
  COALESCE(fo.contributions_fonds, 0)     AS contributions_fonds,
  COALESCE(asu.assurances_actives, 0)     AS assurances_actives

FROM comptes.clients cl

LEFT JOIN (
  SELECT client_id, COUNT(*) AS nombre_comptes, SUM(solde) AS solde_total
    FROM comptes.comptes_bancaires
   WHERE statut = 'actif'
   GROUP BY client_id
) cp ON cp.client_id = cl.id

LEFT JOIN (
  SELECT client_id,
         COUNT(*) FILTER (WHERE statut IN ('actif','en_retard'))       AS credits_actifs,
         SUM(total_a_rembourser - montant_rembourse)
           FILTER (WHERE statut IN ('actif','en_retard'))              AS reste_du,
         COUNT(*) FILTER (WHERE statut IN ('en_retard','declasse'))    AS incidents
    FROM credits.credits
   GROUP BY client_id
) cr ON cr.client_id = cl.id

LEFT JOIN (
  SELECT client_id, SUM(nombre_parts) AS total_parts, SUM(montant_total) AS montant_parts
    FROM cotisations.souscriptions_parts
   WHERE statut = 'actif'
   GROUP BY client_id
) pa ON pa.client_id = cl.id

LEFT JOIN (
  SELECT client_id, COUNT(*) AS plans_epargne
    FROM cotisations.plans_epargne
   WHERE statut = 'actif'
   GROUP BY client_id
) ep ON ep.client_id = cl.id

LEFT JOIN (
  SELECT client_id, SUM(montant) AS contributions_fonds
    FROM cotisations.contributions_fonds
   WHERE type = 'cotisation'
   GROUP BY client_id
) fo ON fo.client_id = cl.id

LEFT JOIN (
  SELECT client_id, COUNT(*) AS assurances_actives
    FROM assurances.souscriptions_assurance
   WHERE statut = 'active'
   GROUP BY client_id
) asu ON asu.client_id = cl.id;

COMMENT ON VIEW comptes.v_situation_client IS
  'Vue 360 d''un sociétaire. Alimente la fiche client et le scoring IA.';

-- =============================================================================
-- Crédits à relancer
-- =============================================================================

CREATE OR REPLACE VIEW credits.v_relances AS
SELECT
  c.id                AS credit_id,
  c.client_id,
  cl.numero_membre,
  cl.prenom || ' ' || cl.nom AS nom_complet,
  cl.telephone,
  c.agence_code,
  c.montant,
  c.total_a_rembourser,
  c.montant_rembourse,
  c.total_a_rembourser - c.montant_rembourse AS reste_du,
  c.statut,

  e.numero            AS echeance_numero,
  e.date_echeance,
  e.montant_total_du - e.montant_paye        AS montant_impaye,
  CURRENT_DATE - e.date_echeance             AS jours_de_retard

FROM credits.credits c
JOIN comptes.clients cl ON cl.id = c.client_id
JOIN credits.echeances e ON e.credit_id = c.id

WHERE c.statut IN ('actif', 'en_retard')
  AND e.statut IN ('a_venir', 'en_retard', 'partiellement_paye')
  AND e.date_echeance < CURRENT_DATE
  AND e.montant_paye < e.montant_total_du

ORDER BY jours_de_retard DESC;

COMMENT ON VIEW credits.v_relances IS
  'Échéances dépassées non soldées, les plus anciennes d''abord.';

-- =============================================================================
-- Santé du réseau
-- =============================================================================

CREATE OR REPLACE VIEW sync.v_sante_reseau AS
SELECT
  j.agence_code,
  j.statut,
  j.derniere_sync_ok,
  j.operations_en_attente,
  EXTRACT(EPOCH FROM (now() - j.derniere_sync_ok))::INT AS secondes_depuis_sync,

  -- Trois cycles de 30 secondes sans signe de vie : l'agence est considérée
  -- hors ligne même si son dernier statut disait le contraire.
  CASE
    WHEN j.derniere_sync_ok IS NULL THEN 'jamais_synchronisee'
    WHEN now() - j.derniere_sync_ok > INTERVAL '90 seconds' THEN 'silencieuse'
    ELSE 'en_ligne'
  END AS etat_reel,

  COALESCE(q.en_echec, 0) AS operations_en_echec

FROM sync.journal_sync j
LEFT JOIN (
  SELECT agence_source, COUNT(*) AS en_echec
    FROM sync.queue_sync
   WHERE statut = 'echec'
   GROUP BY agence_source
) q ON q.agence_source = j.agence_code;

COMMENT ON VIEW sync.v_sante_reseau IS
  'État de synchronisation de chaque agence, avec détection des silencieuses.';

-- =============================================================================
-- Activité par agence sur une période
-- =============================================================================
-- Fonction plutôt que vue : la période est un paramètre.

CREATE OR REPLACE FUNCTION transactions.f_rapport_periode(
  p_agence_code VARCHAR DEFAULT NULL,
  p_debut       DATE    DEFAULT CURRENT_DATE - 30,
  p_fin         DATE    DEFAULT CURRENT_DATE
)
RETURNS TABLE (
  total_depots            BIGINT,
  total_retraits          BIGINT,
  solde_net               BIGINT,
  nombre_transactions     BIGINT,
  nouveaux_comptes        BIGINT,
  credits_accordes        BIGINT,
  montant_credits         BIGINT,
  collectes_validees      BIGINT,
  montant_collectes       BIGINT
)
LANGUAGE sql
STABLE
AS $$
  SELECT
    COALESCE((SELECT SUM(montant) FROM transactions.transactions
               WHERE statut = 'confirme' AND type LIKE 'depot%'
                 AND created_at::date BETWEEN p_debut AND p_fin
                 AND (p_agence_code IS NULL OR agence_code = p_agence_code)), 0),

    COALESCE((SELECT SUM(montant) FROM transactions.transactions
               WHERE statut = 'confirme' AND type LIKE 'retrait%'
                 AND created_at::date BETWEEN p_debut AND p_fin
                 AND (p_agence_code IS NULL OR agence_code = p_agence_code)), 0),

    COALESCE((SELECT SUM(CASE WHEN type LIKE 'depot%' THEN montant ELSE -montant END)
                FROM transactions.transactions
               WHERE statut = 'confirme'
                 AND (type LIKE 'depot%' OR type LIKE 'retrait%')
                 AND created_at::date BETWEEN p_debut AND p_fin
                 AND (p_agence_code IS NULL OR agence_code = p_agence_code)), 0),

    COALESCE((SELECT COUNT(*) FROM transactions.transactions
               WHERE created_at::date BETWEEN p_debut AND p_fin
                 AND (p_agence_code IS NULL OR agence_code = p_agence_code)), 0),

    COALESCE((SELECT COUNT(*) FROM comptes.comptes_bancaires
               WHERE created_at::date BETWEEN p_debut AND p_fin
                 AND (p_agence_code IS NULL OR agence_code = p_agence_code)), 0),

    COALESCE((SELECT COUNT(*) FROM credits.credits
               WHERE created_at::date BETWEEN p_debut AND p_fin
                 AND (p_agence_code IS NULL OR agence_code = p_agence_code)), 0),

    COALESCE((SELECT SUM(montant) FROM credits.credits
               WHERE created_at::date BETWEEN p_debut AND p_fin
                 AND (p_agence_code IS NULL OR agence_code = p_agence_code)), 0),

    COALESCE((SELECT COUNT(*) FROM cotisations.collectes
               WHERE statut = 'validee' AND date_collecte BETWEEN p_debut AND p_fin
                 AND (p_agence_code IS NULL OR agence_code = p_agence_code)), 0),

    COALESCE((SELECT SUM(montant) FROM cotisations.collectes
               WHERE statut = 'validee' AND date_collecte BETWEEN p_debut AND p_fin
                 AND (p_agence_code IS NULL OR agence_code = p_agence_code)), 0);
$$;

COMMENT ON FUNCTION transactions.f_rapport_periode IS
  'Rapport d''activité. Agence NULL = consolidé réseau.';

\echo 'Vues et fonctions créées.'
