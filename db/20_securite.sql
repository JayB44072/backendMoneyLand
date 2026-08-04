-- =============================================================================
-- MyMOFI — Garde-fous en base
-- =============================================================================
-- Ces règles s'appliquent quoi qu'il arrive dans le code applicatif : un bug,
-- une régression ou un accès direct à la base ne peuvent pas les contourner.
--
--   psql -U postgres -d mymofi -f db/20_securite.sql
--
-- Idempotent : réexécutable sans risque.
-- =============================================================================

\set ON_ERROR_STOP on

-- =============================================================================
-- 1. Journal d'audit inaltérable
-- =============================================================================
-- Un établissement de microfinance doit pouvoir prouver qui a fait quoi. Si le
-- journal peut être modifié, il ne prouve plus rien.

CREATE OR REPLACE FUNCTION sync.f_audit_inaltrable()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
  RAISE EXCEPTION
    'Le journal d''audit ne peut être ni modifié ni supprimé (tentative de % sur %)',
    TG_OP, TG_TABLE_NAME
    USING ERRCODE = 'insufficient_privilege';
END;
$$;

DROP TRIGGER IF EXISTS trg_audit_inaltrable ON sync.journal_audit;
CREATE TRIGGER trg_audit_inaltrable
  BEFORE UPDATE OR DELETE ON sync.journal_audit
  FOR EACH ROW EXECUTE FUNCTION sync.f_audit_inaltrable();

-- =============================================================================
-- 2. Grand livre immuable
-- =============================================================================
-- Une transaction confirmée est un fait comptable. On peut la contrepasser par
-- une écriture inverse, jamais la réécrire.

CREATE OR REPLACE FUNCTION transactions.f_transaction_immuable()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
  IF TG_OP = 'DELETE' THEN
    RAISE EXCEPTION
      'Une transaction ne se supprime pas : passez une écriture de contrepassation'
      USING ERRCODE = 'insufficient_privilege';
  END IF;

  -- Les montants et les soldes sont définitifs dès la création.
  IF OLD.montant       IS DISTINCT FROM NEW.montant
  OR OLD.compte_id     IS DISTINCT FROM NEW.compte_id
  OR OLD.type          IS DISTINCT FROM NEW.type
  OR OLD.reference     IS DISTINCT FROM NEW.reference THEN
    RAISE EXCEPTION
      'Le montant, le compte, le type et la référence d''une transaction sont définitifs'
      USING ERRCODE = 'insufficient_privilege';
  END IF;

  -- Une transaction confirmée ou rejetée ne change plus d'état : seule une
  -- transaction en attente peut être tranchée.
  IF OLD.statut IN ('confirme', 'rejete') AND NEW.statut IS DISTINCT FROM OLD.statut THEN
    RAISE EXCEPTION
      'Une transaction % ne peut plus changer de statut', OLD.statut
      USING ERRCODE = 'insufficient_privilege';
  END IF;

  RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_transaction_immuable ON transactions.transactions;
CREATE TRIGGER trg_transaction_immuable
  BEFORE UPDATE OR DELETE ON transactions.transactions
  FOR EACH ROW EXECUTE FUNCTION transactions.f_transaction_immuable();

-- =============================================================================
-- 3. Solde jamais négatif
-- =============================================================================
-- Dernière ligne de défense : même si le verrou applicatif saute, la base
-- refuse de descendre un compte sous zéro.

ALTER TABLE comptes.comptes_bancaires
  DROP CONSTRAINT IF EXISTS chk_solde_positif;

ALTER TABLE comptes.comptes_bancaires
  ADD CONSTRAINT chk_solde_positif CHECK (solde >= 0);

-- Les montants sont toujours strictement positifs : un retrait est un type,
-- pas un montant négatif.
ALTER TABLE transactions.transactions
  DROP CONSTRAINT IF EXISTS chk_montant_positif;

ALTER TABLE transactions.transactions
  ADD CONSTRAINT chk_montant_positif CHECK (montant > 0);

-- =============================================================================
-- 4. Cohérence du grand livre
-- =============================================================================
-- solde_apres doit découler de solde_avant et du montant. Une incohérence ici
-- signalerait une écriture corrompue.

CREATE OR REPLACE FUNCTION transactions.f_verifier_coherence()
RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
  attendu BIGINT;
BEGIN
  -- Une opération en attente de validation ne bouge pas encore le solde.
  IF NEW.statut = 'en_attente_validation' THEN
    RETURN NEW;
  END IF;

  attendu := CASE
    WHEN NEW.type IN ('depot', 'depot_mobile_money', 'transfert_reception')
      THEN NEW.solde_avant + NEW.montant
    WHEN NEW.type IN ('retrait', 'retrait_mobile_money', 'transfert_envoi', 'frais')
      THEN NEW.solde_avant - NEW.montant - COALESCE(NEW.frais, 0)
    ELSE NEW.solde_apres
  END;

  IF NEW.statut = 'confirme' AND NEW.solde_apres <> attendu THEN
    RAISE EXCEPTION
      'Écriture incohérente : solde_apres = % alors que % était attendu (avant = %, montant = %, type = %)',
      NEW.solde_apres, attendu, NEW.solde_avant, NEW.montant, NEW.type
      USING ERRCODE = 'check_violation';
  END IF;

  RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_transaction_coherente ON transactions.transactions;
CREATE TRIGGER trg_transaction_coherente
  BEFORE INSERT OR UPDATE ON transactions.transactions
  FOR EACH ROW EXECUTE FUNCTION transactions.f_verifier_coherence();

-- =============================================================================
-- 5. Horodatage automatique
-- =============================================================================
-- updated_at ne doit pas dépendre de la bonne volonté de l'appelant.

CREATE OR REPLACE FUNCTION public.f_touch_updated_at()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
  NEW.updated_at := now();
  RETURN NEW;
END;
$$;

-- Posé sur toutes les tables qui portent une colonne updated_at.
DO $$
DECLARE
  t RECORD;
BEGIN
  FOR t IN
    SELECT c.table_schema, c.table_name
    FROM information_schema.columns c
    JOIN information_schema.tables tb
      ON tb.table_schema = c.table_schema
     AND tb.table_name  = c.table_name
     AND tb.table_type  = 'BASE TABLE'
    WHERE c.column_name = 'updated_at'
      AND c.table_schema IN
        ('auth','comptes','transactions','credits','cotisations','assurances','preferences','sync','ia')
  LOOP
    EXECUTE format(
      'DROP TRIGGER IF EXISTS trg_touch_updated_at ON %I.%I',
      t.table_schema, t.table_name);
    EXECUTE format(
      'CREATE TRIGGER trg_touch_updated_at BEFORE UPDATE ON %I.%I
       FOR EACH ROW EXECUTE FUNCTION public.f_touch_updated_at()',
      t.table_schema, t.table_name);
  END LOOP;
END;
$$;

-- =============================================================================
-- 6. Crédit : le remboursement ne dépasse jamais le dû
-- =============================================================================

CREATE OR REPLACE FUNCTION credits.f_verifier_remboursement()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
  IF NEW.montant_rembourse > NEW.total_a_rembourser THEN
    RAISE EXCEPTION
      'Le remboursement (%) dépasse le total dû (%)',
      NEW.montant_rembourse, NEW.total_a_rembourser
      USING ERRCODE = 'check_violation';
  END IF;

  -- Un crédit intégralement remboursé bascule seul : évite qu'un oubli
  -- applicatif laisse un dossier soldé en statut « actif ».
  IF NEW.montant_rembourse >= NEW.total_a_rembourser AND NEW.statut IN ('actif', 'en_retard') THEN
    NEW.statut := 'solde';
  END IF;

  RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS trg_credit_remboursement ON credits.credits;
CREATE TRIGGER trg_credit_remboursement
  BEFORE INSERT OR UPDATE ON credits.credits
  FOR EACH ROW EXECUTE FUNCTION credits.f_verifier_remboursement();

ALTER TABLE credits.echeances
  DROP CONSTRAINT IF EXISTS chk_echeance_paiement;

ALTER TABLE credits.echeances
  ADD CONSTRAINT chk_echeance_paiement
  CHECK (montant_paye >= 0 AND montant_paye <= montant_total_du);

-- =============================================================================
-- 7. Passage automatique en retard
-- =============================================================================
-- Appelée par une tâche planifiée quotidienne. Renvoie le nombre de crédits
-- reclassés pour que l'appelant puisse le journaliser.

CREATE OR REPLACE FUNCTION credits.f_marquer_retards()
RETURNS TABLE (echeances_marquees INT, credits_marques INT)
LANGUAGE plpgsql
AS $$
DECLARE
  n_ech INT;
  n_cred INT;
BEGIN
  UPDATE credits.echeances
     SET statut = 'en_retard'
   WHERE date_echeance < CURRENT_DATE
     AND statut IN ('a_venir', 'partiellement_paye')
     AND montant_paye < montant_total_du;
  GET DIAGNOSTICS n_ech = ROW_COUNT;

  UPDATE credits.credits c
     SET statut = 'en_retard'
   WHERE c.statut = 'actif'
     AND EXISTS (
       SELECT 1 FROM credits.echeances e
        WHERE e.credit_id = c.id AND e.statut = 'en_retard'
     );
  GET DIAGNOSTICS n_cred = ROW_COUNT;

  RETURN QUERY SELECT n_ech, n_cred;
END;
$$;

-- =============================================================================
-- 8. Purge des sessions expirées
-- =============================================================================

CREATE OR REPLACE FUNCTION auth.f_purger_sessions()
RETURNS INT
LANGUAGE plpgsql
AS $$
DECLARE
  n INT;
BEGIN
  DELETE FROM auth.sessions WHERE expire_le < now();
  GET DIAGNOSTICS n = ROW_COUNT;

  DELETE FROM auth.tokens_reinitialisation
   WHERE expire_le < now() OR utilise = true;

  RETURN n;
END;
$$;

-- =============================================================================
-- 9. Solde disponible
-- =============================================================================
-- Retranche le minimum contractuel à laisser sur le compte. La même règle est
-- appliquée côté Go ; l'avoir ici permet aux vues et aux rapports de s'en
-- servir sans dupliquer la logique.

CREATE OR REPLACE FUNCTION comptes.f_solde_disponible(p_compte_id UUID)
RETURNS BIGINT
LANGUAGE sql
STABLE
AS $$
  SELECT GREATEST(
    0,
    c.solde - CASE c.type
      WHEN 'CA' THEN 10000
      WHEN 'CE' THEN 5000
      ELSE 5000
    END
  )
  FROM comptes.comptes_bancaires c
  WHERE c.id = p_compte_id;
$$;

\echo 'Garde-fous en base installés.'
