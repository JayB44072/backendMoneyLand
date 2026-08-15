-- ═══════════════════════════════════════════════════════════════════════════
--  MyMOFI — Données initiales : TOUT le personnel + clients de test
--
--  Mot de passe personnel : demo1234 (bcrypt, coût 12)
--  Code PIN clients       : 1234     (bcrypt, coût 12)
--
--  Exécution :
--    psql -U postgres -h 127.0.0.1 -p 5432 -d mymofi -f 40_seed_personnel.sql
-- ═══════════════════════════════════════════════════════════════════════════

-- ══════════════════════════════════════════════════════════════════════════
--  DIRECTION GÉNÉRALE (siège DLA)
-- ══════════════════════════════════════════════════════════════════════════

INSERT INTO auth.utilisateurs
  (telephone, email, type_acteur, mot_de_passe, role, prenom, nom, agence_code)
VALUES
  ('677716918', 'jb.tchuisseu@moneyland.cm', 'personnel',
   '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy',
   'direction_generale', 'Jean-Baptiste', 'Tchuisseu', 'DLA'),

  ('667494321', 'mc.fotso@moneyland.cm', 'personnel',
   '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy',
   'direction_generale', 'Marie-Claire', 'Fotso', 'DLA'),

  ('667494328', 'dg@gmail.com', 'personnel',
   '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy',
   'direction_generale', 'jason', 'Fotso', 'DLA')
ON CONFLICT (telephone) DO NOTHING;

-- Comité de crédit général (siège DLA, portée réseau)
INSERT INTO auth.utilisateurs
  (telephone, email, type_acteur, mot_de_passe, role, prenom, nom, agence_code)
VALUES
  ('690112233', 'p.nganou@moneyland.cm', 'personnel',
   '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy',
   'comite_credit_general', 'Paul', 'Nganou', 'DLA'),

  ('690112234', 'c.djomou@moneyland.cm', 'personnel',
   '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy',
   'comite_credit_general', 'Cécile', 'Djomou', 'DLA')
ON CONFLICT (telephone) DO NOTHING;

-- ══════════════════════════════════════════════════════════════════════════
--  AGENCE DLA — Douala (Siège)
-- ══════════════════════════════════════════════════════════════════════════

INSERT INTO auth.utilisateurs
  (telephone, email, type_acteur, mot_de_passe, role, prenom, nom, agence_code)
VALUES
  ('672716901', 's.mbarga@moneyland.cm',    'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'directeur_agence',       'Samuel',     'Mbarga',    'DLA'),
  ('672716902', 'e.ngono@moneyland.cm',     'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'representant_directeur', 'Estelle',    'Ngono',     'DLA'),
  ('672716903', 'f.tagne@moneyland.cm',     'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'comite_credit_agence',   'Fabrice',    'Tagne',     'DLA'),
  ('672716904', 'h.mouafo@moneyland.cm',    'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'comite_credit_agence',   'Henriette',  'Mouafo',    'DLA'),
  ('672716905', 's.kemgang@moneyland.cm',   'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'guichetiere',            'Sandrine',   'Kemgang',   'DLA'),
  ('672716906', 'n.talla@moneyland.cm',     'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'guichetiere',            'Nadège',     'Talla',     'DLA'),
  ('672716907', 'j.fonkou@moneyland.cm',    'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'caissiere',              'Judith',     'Fonkou',    'DLA'),
  ('672716908', 'c.wanko@moneyland.cm',     'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'caissiere',              'Christelle', 'Wanko',     'DLA'),
  ('672716909', 'r.nkenfack@moneyland.cm',  'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'agent_collecte',         'Rodrigue',   'Nkenfack',  'DLA'),
  ('672716910', 'a.kouam@moneyland.cm',     'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'agent_collecte',         'Alain',      'Kouam',     'DLA')
ON CONFLICT (telephone) DO NOTHING;

-- ══════════════════════════════════════════════════════════════════════════
--  AGENCE LOUM
-- ══════════════════════════════════════════════════════════════════════════

INSERT INTO auth.utilisateurs
  (telephone, email, type_acteur, mot_de_passe, role, prenom, nom, agence_code)
VALUES
  ('681133001', 't.nkwenti@moneyland.cm',   'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'directeur_agence',       'Thomas',     'Nkwenti',   'LOUM'),
  ('681133002', 'f.tientcheu@moneyland.cm', 'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'representant_directeur', 'Florence',   'Tientcheu', 'LOUM'),
  ('681133003', 'd.simo@moneyland.cm',      'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'comite_credit_agence',   'Dieudonné',  'Simo',      'LOUM'),
  ('681133004', 'b.nguimfack@moneyland.cm', 'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'comite_credit_agence',   'Berthe',     'Nguimfack', 'LOUM'),
  ('681133005', 'p.kengne@moneyland.cm',    'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'guichetiere',            'Pauline',    'Kengne',    'LOUM'),
  ('681133006', 'b.mboua@moneyland.cm',     'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'guichetiere',            'Brigitte',   'Mboua',     'LOUM'),
  ('681133007', 'a.djomo@moneyland.cm',     'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'caissiere',              'Aline',      'Djomo',     'LOUM'),
  ('681133008', 'v.sokeng@moneyland.cm',    'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'caissiere',              'Viviane',    'Sokeng',    'LOUM'),
  ('681133009', 'e.feussi@moneyland.cm',    'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'agent_collecte',         'Éric',       'Feussi',    'LOUM'),
  ('681133010', 'm.takam@moneyland.cm',     'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'agent_collecte',         'Marcel',     'Takam',     'LOUM')
ON CONFLICT (telephone) DO NOTHING;

-- ══════════════════════════════════════════════════════════════════════════
--  AGENCE KRB — Kribi
-- ══════════════════════════════════════════════════════════════════════════

INSERT INTO auth.utilisateurs
  (telephone, email, type_acteur, mot_de_passe, role, prenom, nom, agence_code)
VALUES
  ('691667901', 'j.mbock@moneyland.cm',     'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'directeur_agence',       'Joseph',     'Mbock',     'KRB'),
  ('691667902', 'p.ndongo@moneyland.cm',    'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'representant_directeur', 'Pascaline',  'Ndongo',    'KRB'),
  ('691667903', 'a.mekoulou@moneyland.cm',  'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'comite_credit_agence',   'André',      'Mekoulou',  'KRB'),
  ('691667904', 'm.biyick@moneyland.cm',    'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'comite_credit_agence',   'Marguerite', 'Biyick',    'KRB'),
  ('691667905', 'e.ngobassa@moneyland.cm',  'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'guichetiere',            'Émilienne',  'Ngo Bassa', 'KRB'),
  ('691667906', 'r.ekambi@moneyland.cm',    'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'guichetiere',            'Rachelle',   'Ekambi',    'KRB'),
  ('691667907', 'j.mouelle@moneyland.cm',   'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'caissiere',              'Joëlle',     'Mouelle',   'KRB'),
  ('691667908', 'n.essomba@moneyland.cm',   'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'caissiere',              'Nathalie',   'Essomba',   'KRB'),
  ('691667909', 'r.minkoulou@moneyland.cm', 'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'agent_collecte',         'Roger',      'Minkoulou', 'KRB'),
  ('691667910', 'g.manga@moneyland.cm',     'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'agent_collecte',         'Gaston',     'Manga',     'KRB')
ON CONFLICT (telephone) DO NOTHING;

-- ══════════════════════════════════════════════════════════════════════════
--  AGENCE BSA — Bansoa
-- ══════════════════════════════════════════════════════════════════════════

INSERT INTO auth.utilisateurs
  (telephone, email, type_acteur, mot_de_passe, role, prenom, nom, agence_code)
VALUES
  ('672395901', 'p.djoufack@moneyland.cm',  'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'directeur_agence',       'Pierre',     'Djoufack',  'BSA'),
  ('672395902', 't.kuetche@moneyland.cm',   'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'representant_directeur', 'Thérèse',    'Kuetche',   'BSA'),
  ('672395903', 'm.kenfack@moneyland.cm',   'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'comite_credit_agence',   'Martin',     'Kenfack',   'BSA'),
  ('672395904', 'e.tankoua@moneyland.cm',   'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'comite_credit_agence',   'Élisabeth',  'Tankoua',   'BSA'),
  ('672395905', 's.magne@moneyland.cm',     'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'guichetiere',            'Solange',    'Magne',     'BSA'),
  ('672395906', 'f.dongmo@moneyland.cm',    'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'guichetiere',            'Félicité',   'Dongmo',    'BSA'),
  ('672395907', 'r.tatchuim@moneyland.cm',  'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'caissiere',              'Rosine',     'Tatchuim',  'BSA'),
  ('672395908', 'g.sonfack@moneyland.cm',   'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'caissiere',              'Gisèle',     'Sonfack',   'BSA'),
  ('672395909', 's.metchueng@moneyland.cm', 'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'agent_collecte',         'Sylvain',    'Metchueng', 'BSA'),
  ('672395910', 'v.ngouadjio@moneyland.cm', 'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'agent_collecte',         'Victor',     'Ngouadjio', 'BSA')
ON CONFLICT (telephone) DO NOTHING;

-- ══════════════════════════════════════════════════════════════════════════
--  AGENCE PKM — Penka-Michel
-- ══════════════════════════════════════════════════════════════════════════

INSERT INTO auth.utilisateurs
  (telephone, email, type_acteur, mot_de_passe, role, prenom, nom, agence_code)
VALUES
  ('670657001', 'f.djuikwo@moneyland.cm',   'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'directeur_agence',       'François',   'Djuikwo',   'PKM'),
  ('670657002', 'j.mefire@moneyland.cm',    'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'representant_directeur', 'Jacqueline', 'Mefire',    'PKM'),
  ('670657003', 'a.teguia@moneyland.cm',    'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'comite_credit_agence',   'Augustin',   'Teguia',    'PKM'),
  ('670657004', 'm.feudjio@moneyland.cm',   'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'comite_credit_agence',   'Monique',    'Feudjio',   'PKM'),
  ('670657005', 's.tamo@moneyland.cm',      'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'guichetiere',            'Séraphine',  'Tamo',      'PKM'),
  ('670657006', 'd.pokam@moneyland.cm',     'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'guichetiere',            'Denise',     'Pokam',     'PKM'),
  ('670657007', 'l.tchinda@moneyland.cm',   'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'caissiere',              'Léontine',   'Tchinda',   'PKM'),
  ('670657008', 'o.mabou@moneyland.cm',     'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'caissiere',              'Odette',     'Mabou',     'PKM'),
  ('670657009', 'c.djiotsa@moneyland.cm',   'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'agent_collecte',         'Célestin',   'Djiotsa',   'PKM'),
  ('670657010', 'b.keugoung@moneyland.cm',  'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'agent_collecte',         'Bruno',      'Keugoung',  'PKM')
ON CONFLICT (telephone) DO NOTHING;

-- ══════════════════════════════════════════════════════════════════════════
--  AGENCE BLS — Balessing
-- ══════════════════════════════════════════════════════════════════════════

INSERT INTO auth.utilisateurs
  (telephone, email, type_acteur, mot_de_passe, role, prenom, nom, agence_code)
VALUES
  ('656231201', 'e.tsafack@moneyland.cm',   'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'directeur_agence',       'Emmanuel',   'Tsafack',   'BLS'),
  ('656231202', 'a.kamdem@moneyland.cm',    'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'representant_directeur', 'Angèle',     'Kamdem',    'BLS'),
  ('656231203', 'r.djoutsop@moneyland.cm',  'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'comite_credit_agence',   'Raphaël',    'Djoutsop',  'BLS'),
  ('656231204', 'e.tsobgni@moneyland.cm',   'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'comite_credit_agence',   'Ernestine',  'Tsobgni',   'BLS'),
  ('656231205', 'm.notue@moneyland.cm',     'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'guichetiere',            'Marceline',  'Notue',     'BLS'),
  ('656231206', 'p.meguem@moneyland.cm',    'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'guichetiere',            'Patricia',   'Meguem',    'BLS'),
  ('656231207', 'y.kuiate@moneyland.cm',    'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'caissiere',              'Yvonne',     'Kuiate',    'BLS'),
  ('656231208', 'm.fongang@moneyland.cm',   'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'caissiere',              'Micheline',  'Fongang',   'BLS'),
  ('656231209', 'h.mezatio@moneyland.cm',   'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'agent_collecte',         'Hervé',      'Mezatio',   'BLS'),
  ('656231210', 'g.domche@moneyland.cm',    'personnel', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', 'agent_collecte',         'Gilbert',    'Domche',    'BLS')
ON CONFLICT (telephone) DO NOTHING;

-- ══════════════════════════════════════════════════════════════════════════
--  CLIENTS DE TEST (2 par agence, PIN : 1234)
-- ══════════════════════════════════════════════════════════════════════════

INSERT INTO auth.utilisateurs
  (telephone, email, type_acteur, code_pin, code_pin_clair, role, prenom, nom, agence_code)
VALUES
  ('699100001', 'j.nana@mail.cm',       'client', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', '1234', 'client', 'Jean',      'Nana',       'DLA'),
  ('699100002', 'a.bello@mail.cm',      'client', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', '1234', 'client', 'Aminata',   'Bello',      'DLA'),
  ('699200001', 'h.djatsa@mail.cm',     'client', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', '1234', 'client', 'Honoré',    'Djatsa',     'LOUM'),
  ('699200002', 'c.fotso@mail.cm',      'client', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', '1234', 'client', 'Carine',    'Fotso',      'LOUM'),
  ('699300001', 'p.mbarga@mail.cm',     'client', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', '1234', 'client', 'Patrice',   'Mbarga',     'KRB'),
  ('699300002', 's.ekotto@mail.cm',     'client', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', '1234', 'client', 'Suzanne',   'Ekotto',     'KRB'),
  ('699400001', 'e.tchatchoua@mail.cm', 'client', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', '1234', 'client', 'Étienne',   'Tchatchoua', 'BSA'),
  ('699400002', 'l.kenmogne@mail.cm',   'client', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', '1234', 'client', 'Laure',     'Kenmogne',   'BSA'),
  ('699500001', 'o.noumsi@mail.cm',     'client', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', '1234', 'client', 'Olivier',   'Noumsi',     'PKM'),
  ('699500002', 'g.mekuate@mail.cm',    'client', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', '1234', 'client', 'Ghislaine', 'Mekuate',    'PKM'),
  ('699600001', 'a.peguim@mail.cm',     'client', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', '1234', 'client', 'Achille',   'Peguim',     'BLS'),
  ('699600002', 'b.teukam@mail.cm',     'client', '$2b$12$dzEEydxXDuLna3oCRRYs9upHZCMqQIR5PEIMOnlu4cW6yXKJhVVhy', '1234', 'client', 'Béatrice',  'Teukam',     'BLS')
ON CONFLICT (telephone) DO NOTHING;
