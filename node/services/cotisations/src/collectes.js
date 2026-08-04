import { Router } from 'express';
import { z } from 'zod';

import {
  authentifier, exigerRole, valider, ok, cree, erreur, interne, asyncHandler,
} from '../../../shared/middleware.js';
import { ROLES, formaterFcfa, voitToutLeReseau } from '../../../shared/organisation.js';
import { ErreurMetier } from './epargnes.js';

const uuid = z.string().uuid('Identifiant invalide');
const montant = z.number().int().positive('Le montant doit être supérieur à zéro');
const dateISO = z.string().regex(/^\d{4}-\d{2}-\d{2}$/, 'Date attendue au format AAAA-MM-JJ');

const schemaPlan = z.object({
  clientId: uuid,
  agentId: uuid,
  montantJournalier: montant,
  frequence: z.enum(['quotidien', 'hebdomadaire']).default('quotidien'),
  compteDestination: uuid,
});

const schemaCollecte = z.object({
  planId: uuid,
  montant,
  dateCollecte: dateISO,
});

const schemaValidation = z.object({
  collecteIds: z.array(uuid).min(1, 'Sélectionnez au moins une collecte'),
});

const peutValider = exigerRole(
  ROLES.CAISSIERE, ROLES.DIRECTEUR_AGENCE,
  ROLES.REPRESENTANT_DIRECTEUR, ROLES.DIRECTION_GENERALE,
);

/** Produit COL-BSA-20260731-0001. Le code agence évite les collisions entre
 *  agences travaillant hors ligne simultanément. */
async function prochaineReference(tx, agenceCode) {
  const jour = new Date().toISOString().slice(0, 10).replace(/-/g, '');
  const prefixe = `COL-${agenceCode}-${jour}-`;
  const total = await tx.collecte.count({ where: { reference: { startsWith: prefixe } } });
  return `${prefixe}${String(total + 1).padStart(4, '0')}`;
}

export function routesCollectes(prisma) {
  const r = Router();
  r.use(authentifier);

  // ─── Plans de collecte ────────────────────────────────────────────────────

  r.get('/plans-collecte', asyncHandler(async (req, res) => {
    const filtres = { actif: true };
    if (!voitToutLeReseau(req.utilisateur.role)) {
      filtres.agenceCode = req.utilisateur.agenceCode;
    }

    // Un agent de collecte ne voit que sa propre tournée.
    if (req.utilisateur.role === ROLES.AGENT_COLLECTE) {
      filtres.agentId = req.utilisateur.id;
    } else if (req.query.agentId) {
      filtres.agentId = req.query.agentId;
    }

    try {
      const plans = await prisma.planCollecte.findMany({
        where: filtres,
        orderBy: { createdAt: 'desc' },
        take: 200,
      });
      ok(res, plans);
    } catch (e) {
      interne(res, e, 'collectes/plans');
    }
  }));

  r.post('/plans-collecte', peutValider, valider(schemaPlan), asyncHandler(async (req, res) => {
    try {
      const plan = await prisma.planCollecte.create({
        data: { ...req.donnees, montantJournalier: BigInt(req.donnees.montantJournalier), agenceCode: req.utilisateur.agenceCode },
      });
      cree(res, plan);
    } catch (e) {
      interne(res, e, 'collectes/creation-plan');
    }
  }));

  // ─── Enregistrement d'une collecte sur le terrain ─────────────────────────

  r.post('/collectes', exigerRole(ROLES.AGENT_COLLECTE, ROLES.CAISSIERE, ROLES.DIRECTEUR_AGENCE),
    valider(schemaCollecte), asyncHandler(async (req, res) => {
      const { planId, montant: mnt, dateCollecte } = req.donnees;

      try {
        const collecte = await prisma.$transaction(async (tx) => {
          const plan = await tx.planCollecte.findUnique({ where: { id: planId } });
          if (!plan) throw new ErreurMetier(404, 'Plan de collecte introuvable', 'PLAN_INTROUVABLE');
          if (!plan.actif) throw new ErreurMetier(400, 'Ce plan de collecte est inactif', 'PLAN_INACTIF');

          // Un agent n'enregistre que pour les clients de sa tournée.
          if (req.utilisateur.role === ROLES.AGENT_COLLECTE && plan.agentId !== req.utilisateur.id) {
            throw new ErreurMetier(403, "Ce client n'est pas dans votre tournée", 'PLAN_NON_ASSIGNE');
          }

          // Une seule collecte par jour et par plan : sinon on ne peut plus
          // reconstituer la tournée ni contrôler la caisse de l'agent.
          const existante = await tx.collecte.findFirst({
            where: { planId, dateCollecte: new Date(dateCollecte), statut: { not: 'annulee' } },
          });
          if (existante) {
            throw new ErreurMetier(400,
              `Une collecte a déjà été enregistrée pour ce client le ${dateCollecte}`,
              'COLLECTE_EXISTANTE');
          }

          return tx.collecte.create({
            data: {
              reference: await prochaineReference(tx, req.utilisateur.agenceCode),
              planId,
              agentId: req.utilisateur.role === ROLES.AGENT_COLLECTE ? req.utilisateur.id : plan.agentId,
              montant: BigInt(mnt),
              dateCollecte: new Date(dateCollecte),
              agenceCode: req.utilisateur.agenceCode,
            },
          });
        });

        cree(res, collecte);
      } catch (e) {
        if (e instanceof ErreurMetier) return erreur(res, e.statut, e.message, e.code);
        interne(res, e, 'collectes/enregistrement');
      }
    }));

  // ─── Collectes en attente de validation en caisse ─────────────────────────

  r.get('/collectes/en-attente', asyncHandler(async (req, res) => {
    const filtres = { statut: 'collectee' };
    if (!voitToutLeReseau(req.utilisateur.role)) {
      filtres.agenceCode = req.utilisateur.agenceCode;
    }
    if (req.utilisateur.role === ROLES.AGENT_COLLECTE) {
      filtres.agentId = req.utilisateur.id;
    } else if (req.query.agentId) {
      filtres.agentId = req.query.agentId;
    }
    if (req.query.date) filtres.dateCollecte = new Date(req.query.date);

    try {
      const collectes = await prisma.collecte.findMany({
        where: filtres,
        orderBy: { dateCollecte: 'desc' },
        take: 300,
      });
      ok(res, collectes);
    } catch (e) {
      interne(res, e, 'collectes/en-attente');
    }
  }));

  // ─── Validation en caisse ─────────────────────────────────────────────────

  r.post('/collectes/validation', peutValider, valider(schemaValidation),
    asyncHandler(async (req, res) => {
      const { collecteIds } = req.donnees;

      try {
        const resultat = await prisma.$transaction(async (tx) => {
          const collectes = await tx.collecte.findMany({ where: { id: { in: collecteIds } } });

          if (collectes.length !== collecteIds.length) {
            throw new ErreurMetier(404, 'Certaines collectes sont introuvables', 'COLLECTE_INTROUVABLE');
          }

          const dejaTraitees = collectes.filter(c => c.statut !== 'collectee');
          if (dejaTraitees.length > 0) {
            throw new ErreurMetier(400,
              `${dejaTraitees.length} collecte(s) ont déjà été traitées`, 'DEJA_TRAITE');
          }

          if (!voitToutLeReseau(req.utilisateur.role)) {
            const horsAgence = collectes.filter(c => c.agenceCode !== req.utilisateur.agenceCode);
            if (horsAgence.length > 0) {
              throw new ErreurMetier(403,
                'Certaines collectes appartiennent à une autre agence', 'AGENCE_NON_AUTORISEE');
            }
          }

          await tx.collecte.updateMany({
            where: { id: { in: collecteIds } },
            data: { statut: 'validee', validePar: req.utilisateur.id, valideLe: new Date() },
          });

          const total = collectes.reduce((s, c) => s + c.montant, 0n);
          return { nombre: collectes.length, montantTotal: total };
        });

        ok(res, {
          ...resultat,
          message: `${resultat.nombre} collecte(s) validée(s) pour ${formaterFcfa(resultat.montantTotal)}. ` +
            `Les montants sont crédités sur les comptes des clients.`,
        });
      } catch (e) {
        if (e instanceof ErreurMetier) return erreur(res, e.statut, e.message, e.code);
        interne(res, e, 'collectes/validation');
      }
    }));

  // ─── Historique d'un plan ─────────────────────────────────────────────────

  r.get('/collectes', asyncHandler(async (req, res) => {
    const filtres = {};
    if (!voitToutLeReseau(req.utilisateur.role)) {
      filtres.agenceCode = req.utilisateur.agenceCode;
    }
    if (req.query.planId) filtres.planId = req.query.planId;
    if (req.query.statut) filtres.statut = req.query.statut;

    try {
      const collectes = await prisma.collecte.findMany({
        where: filtres,
        orderBy: { dateCollecte: 'desc' },
        take: 300,
      });
      ok(res, collectes);
    } catch (e) {
      interne(res, e, 'collectes/historique');
    }
  }));

  return r;
}
