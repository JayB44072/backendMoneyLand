/**
 * Service Config — préférences utilisateur et configuration système.
 *
 * Les seuils et taux de MoneyLand Finances vivent ici. Les autres services les
 * lisent au lieu de les coder en dur : la DG peut donc les ajuster sans
 * redéploiement.
 */

import express from 'express';
import { Router } from 'express';
import { PrismaClient } from '@prisma/client';
import { z } from 'zod';

import {
  authentifier, exigerRole, valider, ok, error, interne,
  asyncHandler, gestionnaireErreurs,
} from '../../../shared/middleware.js';
import { ROLES } from '../../../shared/organisation.js';
import { installerTempsReel, pousserVers, postesConnectes } from './temps-reel.js';

const prisma = new PrismaClient();

/**
 * Paramètres installés au premier démarrage. Ils ne sont créés que s'ils
 * n'existent pas : une valeur ajustée par la DG n'est jamais écrasée.
 */
const PARAMETRES_INITIAUX = [
  { cle: 'seuil_validation_retrait_dg', valeur: '500000',  typeValeur: 'entier',  publique: true,  description: 'Montant au-delà duquel un retrait requiert la validation de la Direction Générale (FCFA)' },
  { cle: 'seuil_credit_comite_general', valeur: '1000000', typeValeur: 'entier',  publique: true,  description: 'Montant au-delà duquel une demande de crédit passe au comité général (FCFA)' },
  { cle: 'taux_epargne_classique',      valeur: '5.00',    typeValeur: 'decimal', publique: true,  description: "Taux d'intérêt annuel d'une épargne classique (%)" },
  { cle: 'taux_epargne_terme',          valeur: '8.00',    typeValeur: 'decimal', publique: true,  description: "Taux d'intérêt annuel d'une épargne à terme (%)" },
  { cle: 'valeur_part_sociale',         valeur: '1000',    typeValeur: 'entier',  publique: true,  description: "Prix unitaire d'une part sociale (FCFA)" },
  { cle: 'part_sociale_membre_complete', valeur: '14000',  typeValeur: 'entier',  publique: true,  description: 'Part sociale totale pour devenir membre à part entière (FCFA)' },
  { cle: 'taux_commission_mobile_money', valeur: '0.0150', typeValeur: 'decimal', publique: false, description: 'Commission prélevée sur les opérations mobile money' },
  { cle: 'seuil_similarite_visage_ia',  valeur: '0.8000',  typeValeur: 'decimal', publique: false, description: 'Score minimum de correspondance entre la CNI et le selfie' },
  { cle: 'version_app_mobile',          valeur: '1.0.0',   typeValeur: 'texte',   publique: true,  description: "Version courante de l'application mobile MyMOFI" },
  { cle: 'version_app_desktop',         valeur: '1.0.0',   typeValeur: 'texte',   publique: true,  description: "Version courante de l'application desktop" },
];

async function installerParametresInitiaux() {
  for (const p of PARAMETRES_INITIAUX) {
    await prisma.configurationSysteme.upsert({
      where: { cle: p.cle },
      update: {}, // une valeur déjà ajustée par la DG reste intacte
      create: p,
    });
  }
  console.log(`config: ${PARAMETRES_INITIAUX.length} system parameters ensured`);
}

/** Contrôle que la valeur soumise correspond bien au type déclaré. */
function valeurCoherente(valeur, typeValeur) {
  switch (typeValeur) {
    case 'entier':
      return /^-?\d+$/.test(valeur);
    case 'decimal':
      return /^-?\d+(\.\d+)?$/.test(valeur);
    case 'booleen':
      return valeur === 'true' || valeur === 'false';
    default:
      return valeur.length > 0;
  }
}

const schemaPreferences = z.object({
  theme: z.enum(['clair', 'sombre', 'systeme']).optional(),
  langue: z.enum(['fr', 'en']).optional(),
  notifPushActive: z.boolean().optional(),
  notifTransactions: z.boolean().optional(),
  notifOffres: z.boolean().optional(),
  notifRappels: z.boolean().optional(),
  notifMisesAJour: z.boolean().optional(),
});

const schemaConfig = z.object({
  valeur: z.string().min(1, 'La valeur ne peut pas être vide'),
});

const schemaJetonPush = z.object({
  jeton: z.string().min(10).max(200),
  plateforme: z.enum(['android', 'ios']).optional(),
});

const schemaNotificationInterne = z.object({
  utilisateurId: z.string().uuid(),
  titre: z.string().min(1).max(150),
  message: z.string().min(1),
  type: z.enum(['transaction', 'compte', 'credit', 'epargne', 'assurance', 'securite', 'information']).optional(),
  cibleId: z.string().uuid().optional(),
  // Route ouverte au clic — chemin applicatif, jamais une URL externe : une
  // notification ne doit pas pouvoir emmener son destinataire hors de l'app.
  lien: z.string().max(200).regex(/^\/[\w\-/]*$/, 'Le lien doit être un chemin interne').optional(),
});

/**
 * Canal Android correspondant au type de notification.
 *
 * Le canal porte l'importance et la vibration : sans lui, un push reçu alors
 * que l'application est fermée retombe sur le canal par défaut, et une alerte
 * de sécurité arrive aussi discrètement qu'une nouveauté produit. Les trois
 * noms doivent rester alignés sur ceux déclarés côté mobile dans
 * `serviceNotifications.ts` — un canal inconnu est ignoré par Android.
 */
function canalDe(type) {
  switch (type) {
    case 'transaction':
    case 'compte':
    case 'credit':
    case 'epargne':
      return 'transactions';
    case 'securite':
      return 'securite';
    default:
      return 'general';
  }
}

/**
 * Envoie le push Expo vers tous les appareils de l'utilisateur.
 *
 * Une notification, un envoi. Les messages ne sont regroupés que par appareil
 * d'un même destinataire — un sociétaire qui a l'application sur son
 * téléphone et sa tablette la reçoit sur les deux. Deux notifications
 * distinctes ne sont jamais fusionnées, et aucune clé de regroupement n'est
 * posée : sur un fil de tontine actif, chacune doit rester lisible
 * séparément plutôt que d'écraser la précédente.
 *
 * Un échec de push n'est jamais bloquant : la notification reste lisible
 * dans l'application.
 */
async function envoyerPushExpo(utilisateurId, titre, message, data) {
  try {
    const prefs = await prisma.preferenceUtilisateur.findUnique({
      where: { utilisateurId },
    });
    if (prefs && !prefs.notifPushActive) return;

    const jetons = await prisma.jetonPush.findMany({ where: { utilisateurId } });
    if (jetons.length === 0) return;

    const messages = jetons.map(j => ({
      to: j.jeton,
      title: titre,
      body: message,
      data: data ?? {},
      sound: 'default',
      channelId: canalDe(data?.type),
      // Une alerte de sécurité doit réveiller l'écran ; le reste peut
      // attendre le prochain déverrouillage sans vider la batterie.
      priority: data?.type === 'securite' ? 'high' : 'default',
    }));

    const rep = await fetch('https://exp.host/--/api/v2/push/send', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(messages),
    });

    if (!rep.ok) {
      console.error('push: expo returned', rep.status);
      return;
    }

    // Retire les jetons devenus invalides (appareil désinstallé).
    const body = await rep.json();
    const tickets = Array.isArray(body?.data) ? body.data : [];
    for (let i = 0; i < tickets.length; i++) {
      if (tickets[i]?.details?.error === 'DeviceNotRegistered') {
        await prisma.jetonPush.delete({ where: { jeton: jetons[i].jeton } }).catch(() => {});
      }
    }
  } catch (e) {
    console.error('push: send failed:', e.message);
  }
}

function routesNotifications() {
  const r = Router();

  // ── Endpoint interne : les autres services créent les notifications ici ──
  // Protégé par un secret partagé au sein du backend, jamais exposé au
  // gateway public.
  r.post('/interne', valider(schemaNotificationInterne), asyncHandler(async (req, res) => {
    const secret = req.get('X-Interne-Secret');
    if (!secret || secret !== (process.env.INTERNE_SECRET || 'mymofi-interne-dev')) {
      return error(res, 401, 'Accès interne uniquement', 'ACCES_REFUSE');
    }

    try {
      const notif = await prisma.notification.create({ data: req.data });

      // Poste allumé : la notification apparaît immédiatement. Poste éteint :
      // le push Expo prend le relais, et la notification attend en base.
      const nonLues = await prisma.notification.count({
        where: { utilisateurId: notif.utilisateurId, lu: false },
      });
      pousserVers(notif.utilisateurId, { type: 'notification', notification: notif, nonLues });

      envoyerPushExpo(notif.utilisateurId, notif.titre, notif.message, {
        type: notif.type,
        cibleId: notif.cibleId,
        lien: notif.lien,
      });
      ok(res, notif, 201);
    } catch (e) {
      interne(res, e, 'notifications/creation');
    }
  }));

  r.use(authentifier);

  r.get('/', asyncHandler(async (req, res) => {
    try {
      const limite = Math.min(Number(req.query.limite) || 50, 100);
      const [notifs, nonLues] = await Promise.all([
        prisma.notification.findMany({
          where: { utilisateurId: req.utilisateur.id },
          orderBy: { createdAt: 'desc' },
          take: limite,
        }),
        prisma.notification.count({
          where: { utilisateurId: req.utilisateur.id, lu: false },
        }),
      ]);
      ok(res, { notifications: notifs, nonLues });
    } catch (e) {
      interne(res, e, 'notifications/liste');
    }
  }));

  r.patch('/tout-lu', asyncHandler(async (req, res) => {
    try {
      await prisma.notification.updateMany({
        where: { utilisateurId: req.utilisateur.id, lu: false },
        data: { lu: true, luLe: new Date() },
      });
      pousserVers(req.utilisateur.id, { type: 'compteur', nonLues: 0 });
      ok(res, { fait: true });
    } catch (e) {
      interne(res, e, 'notifications/tout-lu');
    }
  }));

  r.patch('/:id/lue', asyncHandler(async (req, res) => {
    try {
      const notif = await prisma.notification.findUnique({ where: { id: req.params.id } });
      if (!notif || notif.utilisateurId !== req.utilisateur.id) {
        return error(res, 404, 'Notification introuvable', 'INTROUVABLE');
      }
      const maj = await prisma.notification.update({
        where: { id: notif.id },
        data: { lu: true, luLe: new Date() },
      });

      // Le compteur est recalculé côté serveur : deux postes ouverts sur le
      // même compte doivent afficher le même nombre, pas chacun sa décrémentation.
      const nonLues = await prisma.notification.count({
        where: { utilisateurId: req.utilisateur.id, lu: false },
      });
      pousserVers(req.utilisateur.id, { type: 'compteur', nonLues });

      ok(res, maj);
    } catch (e) {
      interne(res, e, 'notifications/lue');
    }
  }));

  // L'app mobile enregistre son jeton Expo à chaque démarrage.
  r.post('/jeton', valider(schemaJetonPush), asyncHandler(async (req, res) => {
    try {
      const { jeton, plateforme } = req.data;
      const enregistre = await prisma.jetonPush.upsert({
        where: { jeton },
        update: { utilisateurId: req.utilisateur.id, plateforme: plateforme ?? 'android' },
        create: { utilisateurId: req.utilisateur.id, jeton, plateforme: plateforme ?? 'android' },
      });
      ok(res, { id: enregistre.id });
    } catch (e) {
      interne(res, e, 'notifications/jeton');
    }
  }));

  return r;
}

function routesPreferences() {
  const r = Router();
  r.use(authentifier);

  r.get('/', asyncHandler(async (req, res) => {
    try {
      const prefs = await prisma.preferenceUtilisateur.upsert({
        where: { utilisateurId: req.utilisateur.id },
        update: {},
        create: { utilisateurId: req.utilisateur.id },
      });
      ok(res, prefs);
    } catch (e) {
      interne(res, e, 'preferences/lecture');
    }
  }));

  r.patch('/', valider(schemaPreferences), asyncHandler(async (req, res) => {
    try {
      const prefs = await prisma.preferenceUtilisateur.upsert({
        where: { utilisateurId: req.utilisateur.id },
        update: req.data,
        create: { utilisateurId: req.utilisateur.id, ...req.data },
      });
      ok(res, prefs);
    } catch (e) {
      interne(res, e, 'preferences/mise-a-jour');
    }
  }));

  return r;
}

function routesConfig() {
  const r = Router();

  // Les paramètres publics alimentent les applications avant toute connexion
  // (version minimale, seuils affichés au client).
  r.get('/publique', asyncHandler(async (_req, res) => {
    try {
      const params = await prisma.configurationSysteme.findMany({
        where: { publique: true },
        select: { cle: true, valeur: true, typeValeur: true },
      });
      ok(res, params);
    } catch (e) {
      interne(res, e, 'config/publique');
    }
  }));

  r.use(authentifier);

  r.get('/', exigerRole(ROLES.DIRECTION_GENERALE), asyncHandler(async (_req, res) => {
    try {
      const params = await prisma.configurationSysteme.findMany({ orderBy: { cle: 'asc' } });
      ok(res, params);
    } catch (e) {
      interne(res, e, 'config/liste');
    }
  }));

  // Modifier un seuil affecte tout le réseau : DG uniquement.
  r.put('/:cle', exigerRole(ROLES.DIRECTION_GENERALE), valider(schemaConfig),
    asyncHandler(async (req, res) => {
      const { cle } = req.params;
      const { valeur } = req.data;

      try {
        const existant = await prisma.configurationSysteme.findUnique({ where: { cle } });
        if (!existant) {
          return error(res, 404, `Le paramètre « ${cle} » n'existe pas`, 'PARAMETRE_INTROUVABLE');
        }

        if (!valeurCoherente(valeur, existant.typeValeur)) {
          return error(res, 400,
            `La valeur ne correspond pas au type attendu (${existant.typeValeur})`,
            'VALEUR_INVALIDE');
        }

        const maj = await prisma.configurationSysteme.update({
          where: { cle },
          data: { valeur, modifiePar: req.utilisateur.id },
        });
        ok(res, maj);
      } catch (e) {
        interne(res, e, 'config/mise-a-jour');
      }
    }));

  return r;
}

const app = express();
app.use(express.json({ limit: '1mb' }));

app.get('/sante', (_req, res) => res.json({
  service: 'config', statut: 'ok', tempsReel: postesConnectes(),
}));
app.use('/preferences', routesPreferences());
app.use('/config', routesConfig());
app.use('/notifications', routesNotifications());
app.use(gestionnaireErreurs);

const port = process.env.PORT || 8088;

installerParametresInitiaux()
  .catch(e => console.error('config: cannot seed system parameters:', e))
  .finally(() => {
    const serveur = app.listen(port, () => {
      console.log(`config service listening on :${port}`);
    });

    installerTempsReel(serveur);

    for (const signal of ['SIGTERM', 'SIGINT']) {
      process.on(signal, () => {
        serveur.close(async () => {
          await prisma.$disconnect();
          process.exit(0);
        });
      });
    }
  });
