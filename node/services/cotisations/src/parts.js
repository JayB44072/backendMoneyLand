import { Router } from 'express';
import { z } from 'zod';

import {
  authentifier, exigerRole, valider, ok, cree, error, interne, asyncHandler,
} from '../../../shared/middleware.js';
import {
  ROLES, VALEUR_PART_SOCIALE, TAUX_COMMISSION_PARTS,
  PART_SOCIALE_MEMBRE_COMPLETE, formaterFcfa, voitToutLeReseau,
} from '../../../shared/organisation.js';
import { ErreurMetier } from './epargnes.js';

const uuid = z.string().uuid('Identifiant invalide');

const schemaSouscription = z.object({
  clientId: uuid,
  compteId: uuid,
  nombreParts: z.number().int().positive('Le nombre de parts doit être supérieur à zéro'),
});

const schemaDividende = z.object({
  exerciceAnnee: z.number().int().min(2020).max(2100),
  tauxDividende: z.number().positive('Le taux doit être supérieur à zéro').max(100),
});

const gestion = exigerRole(
  ROLES.CLIENT, ROLES.GUICHETIERE, ROLES.CAISSIERE,
  ROLES.DIRECTEUR_AGENCE, ROLES.REPRESENTANT_DIRECTEUR, ROLES.DIRECTION_GENERALE,
);

export function routesParts(prisma) {
  const r = Router();
  r.use(authentifier);

  // ─── Liste des souscriptions ──────────────────────────────────────────────

  r.get('/', asyncHandler(async (req, res) => {
    const filtres = {};
    if (!voitToutLeReseau(req.utilisateur.role)) {
      filtres.agenceCode = req.utilisateur.agenceCode;
    }
    if (req.query.clientId) filtres.clientId = req.query.clientId;

    try {
      const souscriptions = await prisma.souscriptionParts.findMany({
        where: filtres,
        orderBy: { dateSouscription: 'desc' },
        take: 200,
      });
      ok(res, souscriptions);
    } catch (e) {
      interne(res, e, 'parts/liste');
    }
  }));

  // ─── Souscription ─────────────────────────────────────────────────────────

  r.post('/', gestion, valider(schemaSouscription), asyncHandler(async (req, res) => {
    const { clientId, nombreParts } = req.data;
    if (req.utilisateur.role === ROLES.CLIENT && req.utilisateur.id !== clientId) {
      return error(res, 403, "Vous ne pouvez souscrire que pour vous-même", 'NON_AUTORISE');
    }

    try {
      const souscription = await prisma.$transaction(async (tx) => {
        const montantTotal = BigInt(nombreParts) * BigInt(VALEUR_PART_SOCIALE);
        const montantCommission = BigInt(Math.round(Number(montantTotal) * TAUX_COMMISSION_PARTS));

        return tx.souscriptionParts.create({
          data: {
            clientId,
            nombreParts,
            valeurPart: BigInt(VALEUR_PART_SOCIALE),
            montantTotal,
            tauxCommission: TAUX_COMMISSION_PARTS,
            montantCommission,
            dateSouscription: new Date(),
            agenceCode: req.utilisateur.agenceCode,
          },
        });
      });

      cree(res, souscription);
    } catch (e) {
      if (e instanceof ErreurMetier) return error(res, e.statut, e.message, e.code);
      interne(res, e, 'parts/souscription');
    }
  }));

  // ─── Situation d'un sociétaire ────────────────────────────────────────────

  r.get('/situation/:clientId', asyncHandler(async (req, res) => {
    try {
      const souscriptions = await prisma.souscriptionParts.findMany({
        where: { clientId: req.params.clientId, statut: 'actif' },
      });

      const totalParts = souscriptions.reduce((s, x) => s + x.nombreParts, 0);
      const totalVerse = souscriptions.reduce((s, x) => s + x.montantTotal, 0n);
      const cible = BigInt(PART_SOCIALE_MEMBRE_COMPLETE);
      const reste = totalVerse >= cible ? 0n : cible - totalVerse;

      ok(res, {
        totalParts,
        totalVerse,
        partSocialeCible: cible,
        resteAVerser: reste,
        // Mention NB de la plaquette : la part sociale complète s'atteint par
        // petits versements successifs.
        membreComplet: totalVerse >= cible,
        message: reste > 0n
          ? `Il reste ${formaterFcfa(reste)} à verser pour devenir membre à part entière.`
          : 'Part sociale complète : ce client est membre à part entière.',
      });
    } catch (e) {
      interne(res, e, 'parts/situation');
    }
  }));

  // ─── Dividendes ───────────────────────────────────────────────────────────

  r.get('/dividendes', asyncHandler(async (req, res) => {
    const filtres = {};
    if (req.query.souscriptionId) filtres.souscriptionId = req.query.souscriptionId;
    if (req.query.exercice) filtres.exerciceAnnee = Number(req.query.exercice);

    try {
      const dividendes = await prisma.dividende.findMany({
        where: filtres,
        orderBy: { exerciceAnnee: 'desc' },
        take: 200,
      });
      ok(res, dividendes);
    } catch (e) {
      interne(res, e, 'parts/dividendes');
    }
  }));

  // La distribution des dividendes engage tout l'exercice : réservée à la DG.
  r.post('/dividendes/distribution', exigerRole(ROLES.DIRECTION_GENERALE),
    valider(schemaDividende), asyncHandler(async (req, res) => {
      const { exerciceAnnee, tauxDividende } = req.data;

      try {
        const result = await prisma.$transaction(async (tx) => {
          const dejaFait = await tx.dividende.findFirst({ where: { exerciceAnnee } });
          if (dejaFait) {
            throw new ErreurMetier(400,
              `Les dividendes de l'exercice ${exerciceAnnee} ont déjà été distribués`,
              'EXERCICE_DEJA_TRAITE');
          }

          const souscriptions = await tx.souscriptionParts.findMany({ where: { statut: 'actif' } });
          if (souscriptions.length === 0) {
            throw new ErreurMetier(400, 'Aucune souscription active à rémunérer', 'AUCUNE_SOUSCRIPTION');
          }

          let totalDistribue = 0n;
          for (const s of souscriptions) {
            // Arrondi au franc inférieur : l'établissement ne distribue jamais
            // plus que ce qui a été voté.
            const montant = BigInt(Math.floor(Number(s.montantTotal) * (tauxDividende / 100)));
            if (montant <= 0n) continue;

            await tx.dividende.create({
              data: { souscriptionId: s.id, exerciceAnnee, tauxDividende, montant },
            });
            totalDistribue += montant;
          }

          return { nombreSouscriptions: souscriptions.length, totalDistribue };
        });

        cree(res, {
          ...result,
          message: `Dividendes ${exerciceAnnee} distribués : ${formaterFcfa(resultat.totalDistribue)} ` +
            `sur ${resultat.nombreSouscriptions} souscription(s).`,
        });
      } catch (e) {
        if (e instanceof ErreurMetier) return error(res, e.statut, e.message, e.code);
        interne(res, e, 'parts/distribution-dividendes');
      }
    }));

  return r;
}
