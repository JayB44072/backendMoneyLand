-- ═══════════════════════════════════════════════════════════════════════════
--  MyMOFI — Procédures utilitaires
--
--  Exécution :
--    psql -U postgres -h 127.0.0.1 -p 5432 -d mymofi -f utils.sql
-- ═══════════════════════════════════════════════════════════════════════════

-- Vide la table utilisateurs et ses dépendances (sessions, tokens)
CREATE OR REPLACE PROCEDURE auth.vider_utilisateurs()
LANGUAGE plpgsql
AS $$
BEGIN
  DELETE FROM auth.tokens_reinitialisation;
  DELETE FROM auth.sessions;
  DELETE FROM auth.utilisateurs;
  RAISE NOTICE 'Table auth.utilisateurs vidée (ainsi que sessions et tokens).';
END;
$$;

-- Utilisation :
--   CALL auth.vider_utilisateurs();
