import { Router } from 'express';
import { z } from 'zod';

import {
  authentifier, exigerRole, valider, ok, cree, error, interne, asyncHandler,
} from '../../../shared/middleware.js';
import { ROLES, formaterFcfa, voitToutLeReseau } from '../../../shared/organisation.js';
import { ErreurMetier } from './epargnes.js';

const uuid = z.string().uuid('Identifiant invalide');
const montant = z.number().int().positive('Le montant doit être supérieur à zéro');

const schemaContribution = z.object({
  clientId: uuid,
  compteId: uuid,
  montant,
  type: z.enum(['cotisation', 'remboursement']).default('cotisation'),
});

const schemaDemande = z.object({
  clientId: uuid,
  motif: z.string().min(10, 'Décrivez le motif en au moins 10 caractères').max(1000),
  montantDemande: montant,
});

const schemaTraitement = z.object({
  decision: z.enum(['approuver', 'refuser']),
  montantAccorde: montant.optional(),
  motif: z.string().max(500).optional(),
});

const gestion = exigerRole(
  ROLES.GUICHETIERE, ROLES.DIRECTEUR_AGENCE,
  ROLES.REPRESENTANT_DIRECTEUR, ROLES.DIRECTION_GENERALE,
);

// Le client contribue et demande une aide lui-même depuis le mobile ; le
// personnel peut aussi le faire pour lui au guichet.
const contribution = exigerRole(
  ROLES.CLIENT, ROLES.GUICHETIERE, ROLES.DIRECTEUR_AGENCE,
  ROLES.REPRESENTANT_DIRECTEUR, ROLES.DIRECTION_GENERALE,
);

function refuserSiAutrui(req, res, clientIdCible) {
  if (req.utilisateur.role === ROLES.CLIENT && req.utilisateur.id !== clientIdCible) {
    error(res, 403, "Vous ne pouvez agir que pour vous-même", 'NON_AUTORISE');
    return true;
  }
  return false;
}

export function routesFonds(prisma) {
  const r = Router();
  r.use(authentifier);

  // ─── Contributions ────────────────────────────────────────────────────────

  r.post('/contributions', contribution, valider(schemaContribution), asyncHandler(async (req, res) => {
    const { clientId, montant: mnt, type } = req.data;
    if (refuserSiAutrui(req, res, clientId)) return;

    try {
      const contribution = await prisma.contributionFonds.create({
        data: {
          clientId,
          montant: BigInt(mnt),
          type,
          effectuePar: req.utilisateur.id,
          agenceCode: req.utilisateur.agenceCode,
        },
      });
      cree(res, contribution);
    } catch (e) {
      interne(res, e, 'fonds/contribution');
    }
  }));

  r.get('/contributions', asyncHandler(async (req, res) => {
    const filtres = {};
    if (!voitToutLeReseau(req.utilisateur.role)) {
      filtres.agenceCode = req.utilisateur.agenceCode;
    }
    if (req.query.clientId) filtres.clientId = req.query.clientId;

    try {
      const contributions = await prisma.contributionFonds.findMany({
        where: filtres,
        orderBy: { createdAt: 'desc' },
        take: 200,
      });
      ok(res, contributions);
    } catch (e) {
      interne(res, e, 'fonds/liste-contributions');
    }
  }));

  // ─── Demandes d'aide ──────────────────────────────────────────────────────

  r.post('/demandes', contribution, valider(schemaDemande), asyncHandler(async (req, res) => {
    const { clientId, motif, montantDemande } = req.data;
    if (refuserSiAutrui(req, res, clientId)) return;

    try {
      const demande = await prisma.$transaction(async (tx) => {
        // Le fonds est un mécanisme d'entraide : on n'y puise que si l'on y a
        // contribué.
        const contributions = await tx.contributionFonds.findMany({
          where: { clientId, type: 'cotisation' },
        });
        if (contributions.length === 0) {
          throw new ErreurMetier(400,
            "Ce client n'a jamais contribué au fonds de solidarité",
            'AUCUNE_CONTRIBUTION');
        }

        const enCours = await tx.demandeFonds.findFirst({
          where: { clientId, statut: { in: ['soumise', 'approuvee'] } },
        });
        if (enCours) {
          throw new ErreurMetier(400,
            'Ce client a déjà une demande en cours de traitement',
            'DEMANDE_EN_COURS');
        }

        // Plafond : le double de ce que le client a versé. Cela évite qu'une
        // seule demande vide le fonds au détriment des autres sociétaires.
        const totalContribue = contributions.reduce((s, c) => s + c.montant, 0n);
        const plafond = totalContribue * 2n;
        if (BigInt(montantDemande) > plafond) {
          throw new ErreurMetier(400,
            `Le montant demandé dépasse le plafond de ce client (${formaterFcfa(plafond)}, ` +
              `soit le double de ses ${formaterFcfa(totalContribue)} de contributions)`,
            'PLAFOND_DEPASSE');
        }

        return tx.demandeFonds.create({
          data: {
            clientId,
            motif,
            montantDemande: BigInt(montantDemande),
            agenceCode: req.utilisateur.agenceCode,
          },
        });
      });

      cree(res, demande);
    } catch (e) {
      if (e instanceof ErreurMetier) return error(res, e.statut, e.message, e.code);
      interne(res, e, 'fonds/demande');
    }
  }));

  r.get('/demandes', asyncHandler(async (req, res) => {
    const filtres = {};
    if (!voitToutLeReseau(req.utilisateur.role)) {
      filtres.agenceCode = req.utilisateur.agenceCode;
    }
    if (req.query.statut) filtres.statut = req.query.statut;
    if (req.query.clientId) filtres.clientId = req.query.clientId;

    try {
      const demandes = await prisma.demandeFonds.findMany({
        where: filtres,
        orderBy: { createdAt: 'desc' },
        take: 200,
      });
      ok(res, demandes);
    } catch (e) {
      interne(res, e, 'fonds/liste-demandes');
    }
  }));

  // ─── Traitement d'une demande ─────────────────────────────────────────────

  r.patch('/demandes/:id', exigerRole(
    ROLES.DIRECTEUR_AGENCE, ROLES.REPRESENTANT_DIRECTEUR, ROLES.DIRECTION_GENERALE,
  ), valider(schemaTraitement), asyncHandler(async (req, res) => {
    const { decision, montantAccorde, motif } = req.data;
    const id = req.params.id;

    if (decision === 'refuser' && !motif?.trim()) {
      return error(res, 400, 'Un motif est obligatoire pour refuser une demande', 'MOTIF_REQUIS');
    }
    if (decision === 'approuver' && !montantAccorde) {
      return error(res, 400, 'Précisez le montant accordé', 'MONTANT_REQUIS');
    }

    try {
      const demande = await prisma.$transaction(async (tx) => {
        const existante = await tx.demandeFonds.findUnique({ where: { id } });
        if (!existante) throw new ErreurMetier(404, 'Demande introuvable', 'DEMANDE_INTROUVABLE');
        if (existante.statut !== 'soumise') {
          throw new ErreurMetier(400, 'Cette demande a déjà été traitée', 'DEJA_TRAITE');
        }
        if (decision === 'approuver' && BigInt(montantAccorde) > existante.montantDemande) {
          throw new ErreurMetier(400,
            'Le montant accordé ne peut pas dépasser le montant demandé',
            'MONTANT_EXCESSIF');
        }

        return tx.demandeFonds.update({
          where: { id },
          data: {
            statut: decision === 'approuver' ? 'approuvee' : 'refusee',
            montantAccorde: decision === 'approuver' ? BigInt(montantAccorde) : null,
            motifRefus: decision === 'refuser' ? motif : null,
            traitePar: req.utilisateur.id,
            traiteLe: new Date(),
          },
        });
      });

      ok(res, demande);
    } catch (e) {
      if (e instanceof ErreurMetier) return error(res, e.statut, e.message, e.code);
      interne(res, e, 'fonds/traitement');
    }
  }));

  // ─── Situation globale du fonds ───────────────────────────────────────────

  r.get('/situation', asyncHandler(async (req, res) => {
    const filtres = voitToutLeReseau(req.utilisateur.role)
      ? {}
      : { agenceCode: req.utilisateur.agenceCode };

    try {
      const [contributions, demandesVersees] = await Promise.all([
        prisma.contributionFonds.findMany({ where: filtres }),
        prisma.demandeFonds.findMany({ where: { ...filtres, statut: { in: ['approuvee', 'versee'] } } }),
      ]);

      const totalCollecte = contributions.reduce((s, c) => s + c.montant, 0n);
      const totalVerse = demandesVersees.reduce((s, d) => s + (d.montantAccorde ?? 0n), 0n);

      ok(res, {
        totalCollecte,
        totalVerse,
        soldeDisponible: totalCollecte - totalVerse,
        nombreContributeurs: new Set(contributions.map(c => c.clientId)).size,
        nombreBeneficiaires: demandesVersees.length,
      });
    } catch (e) {
      interne(res, e, 'fonds/situation');
    }
  }));

  return r;
}
