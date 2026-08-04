import { Router } from 'express';
import { z } from 'zod';

import {
  authentifier, exigerRole, valider, ok, cree, erreur, interne, asyncHandler,
} from '../../../shared/middleware.js';
import { ROLES, formaterFcfa, voitToutLeReseau } from '../../../shared/organisation.js';
import { ErreurMetier } from './epargnes.js';

const uuid = z.string().uuid('Identifiant invalide');

const schemaTontine = z.object({
  nom: z.string().min(3, 'Le nom doit faire au moins 3 caractères').max(150),
  createurId: uuid,
  miseParTour: z.number().int().positive('La mise doit être supérieure à zéro'),
  frequence: z.enum(['hebdo', 'mensuel']).default('mensuel'),
  membresIds: z.array(uuid).min(2, 'Une tontine réunit au moins 2 membres').max(50),
});

const schemaCotisation = z.object({
  membreId: uuid,
  numeroTour: z.number().int().positive(),
});

const gestion = exigerRole(
  ROLES.GUICHETIERE, ROLES.CAISSIERE,
  ROLES.DIRECTEUR_AGENCE, ROLES.REPRESENTANT_DIRECTEUR, ROLES.DIRECTION_GENERALE,
);

export function routesTontines(prisma) {
  const r = Router();
  r.use(authentifier);

  // ─── Liste ────────────────────────────────────────────────────────────────

  r.get('/', asyncHandler(async (req, res) => {
    const filtres = {};
    if (!voitToutLeReseau(req.utilisateur.role)) {
      filtres.agenceCode = req.utilisateur.agenceCode;
    }
    if (req.query.clientId) {
      filtres.membres = { some: { clientId: req.query.clientId } };
    }

    try {
      const tontines = await prisma.tontine.findMany({
        where: filtres,
        include: { membres: true },
        orderBy: { createdAt: 'desc' },
        take: 100,
      });
      ok(res, tontines);
    } catch (e) {
      interne(res, e, 'tontines/liste');
    }
  }));

  // ─── Création ─────────────────────────────────────────────────────────────

  r.post('/', gestion, valider(schemaTontine), asyncHandler(async (req, res) => {
    const { nom, createurId, miseParTour, frequence, membresIds } = req.donnees;

    try {
      const tontine = await prisma.$transaction(async (tx) => {
        const uniques = [...new Set(membresIds)];
        if (uniques.length !== membresIds.length) {
          throw new ErreurMetier(400, 'Un même membre figure plusieurs fois', 'MEMBRE_DUPLIQUE');
        }
        if (!uniques.includes(createurId)) {
          throw new ErreurMetier(400,
            'Le créateur doit faire partie des membres', 'CREATEUR_ABSENT');
        }

        const creee = await tx.tontine.create({
          data: {
            nom,
            createurId,
            miseParTour: BigInt(miseParTour),
            frequence,
            nombreMembres: uniques.length,
            statut: 'active',
            agenceCode: req.utilisateur.agenceCode,
          },
        });

        // L'ordre de réception est fixé à la création : chacun sait dès le
        // départ à quel tour il touchera la cagnotte.
        await tx.membreTontine.createMany({
          data: uniques.map((clientId, i) => ({
            tontineId: creee.id,
            clientId,
            ordreReception: i + 1,
          })),
        });

        return tx.tontine.findUnique({ where: { id: creee.id }, include: { membres: true } });
      });

      cree(res, tontine);
    } catch (e) {
      if (e instanceof ErreurMetier) return erreur(res, e.statut, e.message, e.code);
      interne(res, e, 'tontines/creation');
    }
  }));

  // ─── Détail ───────────────────────────────────────────────────────────────

  r.get('/:id', asyncHandler(async (req, res) => {
    try {
      const tontine = await prisma.tontine.findUnique({
        where: { id: req.params.id },
        include: {
          membres: { orderBy: { ordreReception: 'asc' } },
          cotisations: { orderBy: { numeroTour: 'asc' } },
        },
      });
      if (!tontine) return erreur(res, 404, 'Tontine introuvable', 'TONTINE_INTROUVABLE');
      ok(res, tontine);
    } catch (e) {
      interne(res, e, 'tontines/detail');
    }
  }));

  // ─── Enregistrement d'une cotisation ──────────────────────────────────────

  r.post('/:id/cotisations', gestion, valider(schemaCotisation), asyncHandler(async (req, res) => {
    const { membreId, numeroTour } = req.donnees;
    const tontineId = req.params.id;

    try {
      const cotisation = await prisma.$transaction(async (tx) => {
        const tontine = await tx.tontine.findUnique({ where: { id: tontineId } });
        if (!tontine) throw new ErreurMetier(404, 'Tontine introuvable', 'TONTINE_INTROUVABLE');
        if (tontine.statut !== 'active') {
          throw new ErreurMetier(400, "Cette tontine n'est pas active", 'TONTINE_INACTIVE');
        }
        if (numeroTour > tontine.nombreMembres) {
          throw new ErreurMetier(400,
            `Cette tontine ne compte que ${tontine.nombreMembres} tours`, 'TOUR_INVALIDE');
        }

        const membre = await tx.membreTontine.findUnique({ where: { id: membreId } });
        if (!membre || membre.tontineId !== tontineId) {
          throw new ErreurMetier(404, 'Membre introuvable dans cette tontine', 'MEMBRE_INTROUVABLE');
        }

        const deja = await tx.cotisationTontine.findFirst({
          where: { tontineId, membreId, numeroTour },
        });
        if (deja && deja.statut === 'paye') {
          throw new ErreurMetier(400,
            `Ce membre a déjà cotisé pour le tour ${numeroTour}`, 'DEJA_COTISE');
        }

        return deja
          ? tx.cotisationTontine.update({ where: { id: deja.id }, data: { statut: 'paye' } })
          : tx.cotisationTontine.create({
              data: { tontineId, membreId, numeroTour, montant: tontine.miseParTour, statut: 'paye' },
            });
      });

      cree(res, cotisation);
    } catch (e) {
      if (e instanceof ErreurMetier) return erreur(res, e.statut, e.message, e.code);
      interne(res, e, 'tontines/cotisation');
    }
  }));

  // ─── Clôture d'un tour ────────────────────────────────────────────────────

  r.post('/:id/tour-suivant', gestion, asyncHandler(async (req, res) => {
    const tontineId = req.params.id;

    try {
      const resultat = await prisma.$transaction(async (tx) => {
        const tontine = await tx.tontine.findUnique({
          where: { id: tontineId },
          include: { membres: true },
        });
        if (!tontine) throw new ErreurMetier(404, 'Tontine introuvable', 'TONTINE_INTROUVABLE');
        if (tontine.statut !== 'active') {
          throw new ErreurMetier(400, "Cette tontine n'est pas active", 'TONTINE_INACTIVE');
        }

        // On ne passe au tour suivant que si tout le monde a cotisé : c'est la
        // règle qui protège le bénéficiaire du tour.
        const payees = await tx.cotisationTontine.count({
          where: { tontineId, numeroTour: tontine.tourActuel, statut: 'paye' },
        });
        if (payees < tontine.nombreMembres) {
          throw new ErreurMetier(400,
            `${tontine.nombreMembres - payees} membre(s) n'ont pas encore cotisé pour ce tour`,
            'COTISATIONS_INCOMPLETES');
        }

        const beneficiaire = tontine.membres.find(m => m.ordreReception === tontine.tourActuel);
        if (beneficiaire) {
          await tx.membreTontine.update({ where: { id: beneficiaire.id }, data: { aRecu: true } });
        }

        const cagnotte = tontine.miseParTour * BigInt(tontine.nombreMembres);
        const dernierTour = tontine.tourActuel >= tontine.nombreMembres;

        await tx.tontine.update({
          where: { id: tontineId },
          data: dernierTour
            ? { statut: 'terminee' }
            : { tourActuel: tontine.tourActuel + 1 },
        });

        return { beneficiaire, cagnotte, tourClos: tontine.tourActuel, dernierTour };
      });

      ok(res, {
        ...resultat,
        message: resultat.dernierTour
          ? `Dernier tour clos. La tontine est terminée. Cagnotte remise : ${formaterFcfa(resultat.cagnotte)}.`
          : `Tour ${resultat.tourClos} clos. Cagnotte de ${formaterFcfa(resultat.cagnotte)} remise au bénéficiaire.`,
      });
    } catch (e) {
      if (e instanceof ErreurMetier) return erreur(res, e.statut, e.message, e.code);
      interne(res, e, 'tontines/tour-suivant');
    }
  }));

  return r;
}
