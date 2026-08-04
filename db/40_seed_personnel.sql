-- ═══════════════════════════════════════════════════════════════════════════
--  MyMOFI — Données initiales : personnel des agences
--
--  Mot de passe de tous les comptes : demo1234 (bcrypt, coût 12)
--  À changer en production.
--
--  Exécution :
--    psql -U postgres -h 127.0.0.1 -p 5432 -d mymofi -f 40_seed_personnel.sql
-- ═══════════════════════════════════════════════════════════════════════════

INSERT INTO auth.utilisateurs
  (telephone, email, type_acteur, mot_de_passe, role, prenom, nom, agence_code)
VALUES
  -- Direction Générale — Douala
  ('600000001', 'dg@moneyland.cm', 'personnel',
   '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy',
   'direction_generale', 'Alain', 'Fotso', 'DLA'),

  -- Directeur d'agence — Bansoa
  ('672395929', NULL, 'personnel',
   '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy',
   'directeur_agence', 'Patrick', 'Tchuente', 'BSA'),

  -- Guichetière — Bansoa
  ('600000003', 'guichet.bansoa@moneyland.cm', 'personnel',
   '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy',
   'guichetiere', 'Marie', 'Nguemo', 'BSA'),

  -- Caissière — Bansoa
  ('600000004', 'caisse.bansoa@moneyland.cm', 'personnel',
   '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy',
   'caissiere', 'Sandrine', 'Kamga', 'BSA'),

  -- Comité d'agence — Kribi
  ('600000005', 'comite.kribi@moneyland.cm', 'personnel',
   '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy',
   'comite_credit_agence', 'Joseph', 'Mbarga', 'KRB'),

  -- Comité général — Douala
  ('600000006', 'comite.general@moneyland.cm', 'personnel',
   '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy',
   'comite_credit_general', 'Bernard', 'Nkeng', 'DLA'),

  -- Agent de collecte — Loum
  ('681133024', NULL, 'personnel',
   '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy',
   'agent_collecte', 'Emmanuel', 'Talla', 'LOUM')

ON CONFLICT (telephone) DO NOTHING;
