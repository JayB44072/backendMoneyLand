import { Router } from 'express';
import { z } from 'zod';

import {
  authentifier, exigerRole, valider, ok, cree, error, interne, asyncHandler,
} from '../../../shared/middleware.js';
import { ROLES, TAUX_EPARGNE, formaterFcfa, voitToutLeReseau } from '../../../shared/organisation.js';

const uuid = z.string().uuid('Identifiant invalide');
const montant = z.number().int('Le montant doit être un nombre entier').positive('Le montant doit être supérieur à zéro');

const schemaCreation = z.object({
  clientId: uuid,
  compteId: uuid,
  type: z.enum(['classique', 'a_terme'], { message: "Le type doit être « classique » ou « a_terme »" }),
  montantObjectif: montant.optional(),
  dureeMois: z.number().int().min(1).max(120).optional(),
});

const schemaOperation = z.object({
  type: z.enum(['depot', 'retrait'], { message: "L'opération doit être « depot » ou « retrait »" }),
  montant,
});

// Le client alimente et retire lui-même son épargne depuis le mobile ; le
// personnel peut aussi le faire pour lui au guichet.
const gestion = exigerRole(
  ROLES.CLIENT, ROLES.GUICHETIERE, ROLES.CAISSIERE,
  ROLES.DIRECTEUR_AGENCE, ROLES.REPRESENTANT_DIRECTEUR, ROLES.DIRECTION_GENERALE,
);

/** Un client ne peut agir que sur son propre plan — jamais celui d'un tiers. */
function refuserSiAutrui(req, res, clientIdCible) {
  if (req.utilisateur.role === ROLES.CLIENT && req.utilisateur.id !== clientIdCible) {
    error(res, 403, "Vous ne pouvez agir que sur votre propre épargne", 'NON_AUTORISE');
    return true;
  }
  return false;
}

export function routesEpargnes(prisma) {
  const r = Router();
  r.use(authentifier);

  // ─── Liste ────────────────────────────────────────────────────────────────
  r.get('/', asyncHandler(async (req, res) => {
    const filtres = {};
    if (!voitToutLeReseau(req.utilisateur.role)) {
      filtres.agenceCode = req.utilisateur.agenceCode;
    }
    if (req.query.clientId) filtres.clientId = req.query.clientId;

    try {
      const plans = await prisma.planEpargne.findMany({
        where: filtres,
        orderBy: { createdAt: 'desc' },
        take: 200,
      });
      ok(res, plans);
    } catch (e) {
      interne(res, e, 'epargnes/liste');
    }
  }));

  // ─── Création d'un plan ───────────────────────────────────────────────────
  r.post('/', gestion, valider(schemaCreation), asyncHandler(async (req, res) => {
    const { clientId, compteId, type, montantObjectif, dureeMois } = req.data;
    if (refuserSiAutrui(req, res, clientId)) return;

    // Un plan à terme est défini par son objectif et sa durée : sans eux, la
    // date d'échéance et les intérêts ne peuvent pas être calculés.
    if (type === 'a_terme' && (!montantObjectif || !dureeMois)) {
      return error(res, 400,
        "Un plan à terme exige un montant objectif et une durée en mois",
        'PARAMETRES_TERME_MANQUANTS');
    }

    const dateEcheance = type === 'a_terme'
      ? new Date(new Date().setMonth(new Date().getMonth() + dureeMois))
      : null;

    try {
      const plan = await prisma.planEpargne.create({
        data: {
          clientId,
          compteId,
          type,
          tauxInteret: TAUX_EPARGNE[type],
          montantObjectif: montantObjectif ? BigInt(montantObjectif) : null,
          dureeMois: dureeMois ?? null,
          dateEcheance,
          agenceCode: req.utilisateur.agenceCode,
        },
      });
      cree(res, plan);
    } catch (e) {
      interne(res, e, 'epargnes/creation');
    }
  }));

  // ─── Dépôt / retrait sur un plan ──────────────────────────────────────────
  r.post('/:id/operations', gestion, valider(schemaOperation), asyncHandler(async (req, res) => {
    const { type, montant: mnt } = req.data;
    const planId = req.params.id;

    try {
      // Transaction : le solde et l'écriture de mouvement doivent bouger
      // ensemble, ou pas du tout.
      const result = await prisma.$transaction(async (tx) => {
        const plan = await tx.planEpargne.findUnique({ where: { id: planId } });
        if (!plan) throw new ErreurMetier(404, 'Plan d\'épargne introuvable', 'PLAN_INTROUVABLE');
        if (req.utilisateur.role === ROLES.CLIENT && req.utilisateur.id !== plan.clientId) {
          throw new ErreurMetier(403, "Vous ne pouvez agir que sur votre propre épargne", 'NON_AUTORISE');
        }
        if (plan.statut === 'cloture') {
          throw new ErreurMetier(400, 'Ce plan est clôturé', 'PLAN_CLOTURE');
        }

        const dernier = await tx.operationEpargne.findFirst({
          where: { planId },
          orderBy: { createdAt: 'desc' },
        });
        const soldeAvant = dernier ? dernier.soldeApres : 0n;
        const delta = BigInt(mnt);

        if (type === 'retrait') {
          // Un plan à terme se bloque jusqu'à son échéance : c'est la
          // contrepartie du taux bonifié.
          if (plan.type === 'a_terme' && plan.dateEcheance && new Date() < plan.dateEcheance) {
            throw new ErreurMetier(400,
              `Ce plan à terme est bloqué jusqu'au ${plan.dateEcheance.toLocaleDateString('fr-FR')}`,
              'PLAN_BLOQUE');
          }
          if (delta > soldeAvant) {
            throw new ErreurMetier(400,
              `Solde insuffisant. Disponible : ${formaterFcfa(soldeAvant)}`,
              'SOLDE_INSUFFISANT');
          }
        }

        const soldeApres = type === 'depot' ? soldeAvant + delta : soldeAvant - delta;

        const operation = await tx.operationEpargne.create({
          data: {
            planId,
            type,
            montant: delta,
            soldeAvant,
            soldeApres,
            effectuePar: req.utilisateur.id,
          },
        });

        // L'objectif atteint fait basculer le plan : le client est notifié et
        // peut retirer.
        if (plan.montantObjectif && soldeApres >= plan.montantObjectif && plan.statut === 'actif') {
          await tx.planEpargne.update({
            where: { id: planId },
            data: { statut: 'atteint' },
          });
        }

        return { operation, soldeApres };
      });

      cree(res, result);
    } catch (e) {
      if (e instanceof ErreurMetier) return error(res, e.statut, e.message, e.code);
      interne(res, e, 'epargnes/operation');
    }
  }));

  // ─── Détail avec historique ───────────────────────────────────────────────
  r.get('/:id', asyncHandler(async (req, res) => {
    try {
      const plan = await prisma.planEpargne.findUnique({
        where: { id: req.params.id },
        include: { operations: { orderBy: { createdAt: 'desc' }, take: 100 } },
      });
      if (!plan) return error(res, 404, 'Plan d\'épargne introuvable', 'PLAN_INTROUVABLE');

      const dernier = plan.operations[0];
      ok(res, { ...plan, solde: dernier ? dernier.soldeApres : 0n });
    } catch (e) {
      interne(res, e, 'epargnes/detail');
    }
  }));

  return r;
}

/** Erreur portant un message déjà rédigé pour l'utilisateur final. */
export class ErreurMetier extends Error {
  constructor(statut, message, code) {
    super(message);
    this.statut = statut;
    this.code = code;
  }
}
