-- Restriction d'un client en lecture seule, et lien cliquable sur les notifications.
--
-- `bloque_jusqua` existe déjà mais sert au verrouillage après échecs de
-- connexion : c'est un blocage total et automatique. La restriction posée par
-- un chef d'agence est un autre geste métier — le client garde l'accès à son
-- compte mais ne peut plus rien y faire. Les deux doivent coexister sans que
-- l'un efface l'autre.
ALTER TABLE auth.utilisateurs ADD COLUMN IF NOT EXISTS lecture_seule_jusqua TIMESTAMPTZ;
ALTER TABLE auth.utilisateurs ADD COLUMN IF NOT EXISTS motif_restriction TEXT;

-- Destination ouverte au clic sur la notification (route de l'app).
ALTER TABLE preferences.notifications ADD COLUMN IF NOT EXISTS lien VARCHAR(200);
