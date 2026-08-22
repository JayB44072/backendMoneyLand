/**
 * Service Assurances — MoneyLand Finances est intermédiaire, pas assureur.
 *
 * Le risque est porté par le partenaire (Sanlam, ICE Cameroun…). Chaque prime
 * encaissée est ventilée : une commission reste chez MoneyLand, le reste est
 * reversé au partenaire.
 */

import express from 'express';
import { Router } from 'express';
import { PrismaClient } from '@prisma/client';
import { z } from 'zod';

import {
  authentifier, exigerRole, valider, ok, cree, error, interne,
  asyncHandler, gestionnaireErreurs,
} from '../../../shared/middleware.js';
import { ROLES, formaterFcfa, voitToutLeReseau } from '../../../shared/organisation.js';

const prisma = new PrismaClient();
const uuid = z.string().uuid('Identifiant invalide');

const schemaProduit = z.object({
  nom: z.string().min(3).max(150),
  type: z.enum([
    'Automobile', 'Transport', 'Maladie', 'Vie', 'Retraite', 'Incendie',
    'Heritage', 'Voyage', 'Deces', 'ResponsabiliteCivile', 'AccidentIndividuel',
  ]),
  partenaire: z.string().min(2).max(150),
  description: z.string().max(1000).optional(),
  primeMensuelle: z.number().int().positive(),
  montantCouverture: z.number().int().positive(),
  tauxCommissionMl: z.number().min(0).max(1),
});

const schemaSouscription = z.object({
  clientId: uuid,
  compteId: uuid,
  produitId: uuid,
  dureeMois: z.number().int().min(1).max(120).default(12),
});

const schemaSinistre = z.object({
  souscriptionId: uuid,
  dateSinistre: z.string().regex(/^\d{4}-\d{2}-\d{2}$/, 'Date attendue au format AAAA-MM-JJ'),
  description: z.string().min(20, 'Décrivez le sinistre en au moins 20 caractères').max(2000),
  montantReclame: z.number().int().positive(),
});

const schemaTraitementSinistre = z.object({
  statut: z.enum(['en_traitement', 'accepte', 'refuse', 'rembourse']),
  montantRembourse: z.number().int().positive().optional(),
  motifRefus: z.string().max(500).optional(),
  referencePartenaire: z.string().max(100).optional(),
});

class ErreurMetier extends Error {
  constructor(statut, message, code) {
    super(message);
    this.statut = statut;
    this.code = code;
  }
}

async function prochaineReference(tx, agenceCode) {
  const jour = new Date().toISOString().slice(0, 10).replace(/-/g, '');
  const prefixe = `ASS-${agenceCode}-${jour}-`;
  const total = await tx.souscriptionAssurance.count({ where: { reference: { startsWith: prefixe } } });
  return `${prefixe}${String(total + 1).padStart(4, '0')}`;
}

function routes() {
  const r = Router();
  r.use(authentifier);

  // ─── Catalogue ────────────────────────────────────────────────────────────

  r.get('/produits', asyncHandler(async (_req, res) => {
    try {
      const produits = await prisma.produitAssurance.findMany({
        where: { actif: true },
        orderBy: [{ type: 'asc' }, { nom: 'asc' }],
      });
      ok(res, produits);
    } catch (e) {
      interne(res, e, 'assurances/produits');
    }
  }));

  // Le catalogue engage les accords avec les partenaires : DG uniquement.
  r.post('/produits', exigerRole(ROLES.DIRECTION_GENERALE), valider(schemaProduit),
    asyncHandler(async (req, res) => {
      const d = req.data;
      try {
        const produit = await prisma.produitAssurance.create({
          data: {
            ...d,
            primeMensuelle: BigInt(d.primeMensuelle),
            montantCouverture: BigInt(d.montantCouverture),
          },
        });
        cree(res, produit);
      } catch (e) {
        interne(res, e, 'assurances/creation-produit');
      }
    }));

  // ─── Souscriptions ────────────────────────────────────────────────────────

  r.get('/souscriptions', asyncHandler(async (req, res) => {
    const filtres = {};
    if (!voitToutLeReseau(req.utilisateur.role)) {
      filtres.agenceCode = req.utilisateur.agenceCode;
    }
    if (req.query.clientId) filtres.clientId = req.query.clientId;
    if (req.query.statut) filtres.statut = req.query.statut;

    try {
      const souscriptions = await prisma.souscriptionAssurance.findMany({
        where: filtres,
        include: { produit: true },
        orderBy: { createdAt: 'desc' },
        take: 200,
      });

      // Le type d'assurance vit sur le produit ; on le remonte à plat pour que
      // les applications n'aient pas à naviguer dans la relation.
      ok(res, souscriptions.map(s => ({ ...s, typeAssurance: s.produit.type })));
    } catch (e) {
      interne(res, e, 'assurances/souscriptions');
    }
  }));

  // Le client souscrit lui-même depuis le mobile ; le personnel peut aussi
  // souscrire pour un client venu en agence.
  r.post('/souscriptions', exigerRole(
    ROLES.CLIENT, ROLES.GUICHETIERE, ROLES.DIRECTEUR_AGENCE,
    ROLES.REPRESENTANT_DIRECTEUR, ROLES.DIRECTION_GENERALE,
  ), valider(schemaSouscription), asyncHandler(async (req, res) => {
    const { clientId, compteId, produitId, dureeMois } = req.data;
    if (req.utilisateur.role === ROLES.CLIENT && req.utilisateur.id !== clientId) {
      return error(res, 403, "Vous ne pouvez souscrire que pour vous-même", 'NON_AUTORISE');
    }

    try {
      const souscription = await prisma.$transaction(async (tx) => {
        const produit = await tx.produitAssurance.findUnique({ where: { id: produitId } });
        if (!produit) throw new ErreurMetier(404, 'Produit d\'assurance introuvable', 'PRODUIT_INTROUVABLE');
        if (!produit.actif) throw new ErreurMetier(400, "Ce produit n'est plus commercialisé", 'PRODUIT_INACTIF');

        const active = await tx.souscriptionAssurance.findFirst({
          where: { clientId, produitId, statut: 'active' },
        });
        if (active) {
          throw new ErreurMetier(400,
            'Ce client a déjà une souscription active sur ce produit', 'SOUSCRIPTION_EXISTANTE');
        }

        // Ventilation de la prime : arrondi au franc inférieur pour la
        // commission, le partenaire reçoit le reste — jamais moins que prévu.
        const prime = produit.primeMensuelle;
        const commission = BigInt(Math.floor(Number(prime) * Number(produit.tauxCommissionMl)));
        const partPartenaire = prime - commission;

        const debut = new Date();
        const fin = new Date(debut);
        fin.setMonth(fin.getMonth() + dureeMois);

        return tx.souscriptionAssurance.create({
          data: {
            reference: await prochaineReference(tx, req.utilisateur.agenceCode),
            clientId,
            compteId,
            produitId,
            primeMensuelle: prime,
            commissionMl: commission,
            montantPartenaire: partPartenaire,
            dateDebut: debut,
            dateFin: fin,
            agenceCode: req.utilisateur.agenceCode,
          },
          include: { produit: true },
        });
      });

      cree(res, { ...souscription, typeAssurance: souscription.produit.type });
    } catch (e) {
      if (e instanceof ErreurMetier) return error(res, e.statut, e.message, e.code);
      interne(res, e, 'assurances/souscription');
    }
  }));

  // ─── Sinistres ────────────────────────────────────────────────────────────

  r.get('/sinistres', asyncHandler(async (req, res) => {
    const filtres = {};
    if (req.query.souscriptionId) filtres.souscriptionId = req.query.souscriptionId;
    if (req.query.statut) filtres.statut = req.query.statut;

    try {
      const sinistres = await prisma.sinistre.findMany({
        where: filtres,
        include: { souscription: { include: { produit: true } } },
        orderBy: { createdAt: 'desc' },
        take: 200,
      });
      ok(res, sinistres);
    } catch (e) {
      interne(res, e, 'assurances/sinistres');
    }
  }));

  r.post('/sinistres', valider(schemaSinistre), asyncHandler(async (req, res) => {
    const { souscriptionId, dateSinistre, description, montantReclame } = req.data;

    try {
      const sinistre = await prisma.$transaction(async (tx) => {
        const souscription = await tx.souscriptionAssurance.findUnique({
          where: { id: souscriptionId },
          include: { produit: true },
        });
        if (!souscription) throw new ErreurMetier(404, 'Souscription introuvable', 'SOUSCRIPTION_INTROUVABLE');
        if (souscription.statut !== 'active') {
          throw new ErreurMetier(400,
            "Cette souscription n'est pas active : aucun sinistre ne peut être déclaré",
            'SOUSCRIPTION_INACTIVE');
        }

        // Un sinistre antérieur au contrat n'est pas couvert.
        const date = new Date(dateSinistre);
        if (date < souscription.dateDebut) {
          throw new ErreurMetier(400,
            `Le sinistre est antérieur au début du contrat (${souscription.dateDebut.toLocaleDateString('fr-FR')})`,
            'SINISTRE_HORS_PERIODE');
        }
        if (BigInt(montantReclame) > souscription.produit.montantCouverture) {
          throw new ErreurMetier(400,
            `Le montant réclamé dépasse la couverture du contrat (${formaterFcfa(souscription.produit.montantCouverture)})`,
            'MONTANT_HORS_COUVERTURE');
        }

        return tx.sinistre.create({
          data: {
            souscriptionId,
            dateSinistre: date,
            description,
            montantReclame: BigInt(montantReclame),
          },
        });
      });

      cree(res, sinistre);
    } catch (e) {
      if (e instanceof ErreurMetier) return error(res, e.statut, e.message, e.code);
      interne(res, e, 'assurances/declaration-sinistre');
    }
  }));

  r.patch('/sinistres/:id', exigerRole(
    ROLES.DIRECTEUR_AGENCE, ROLES.REPRESENTANT_DIRECTEUR, ROLES.DIRECTION_GENERALE,
  ), valider(schemaTraitementSinistre), asyncHandler(async (req, res) => {
    const { statut, montantRembourse, motifRefus, referencePartenaire } = req.data;

    if (statut === 'refuse' && !motifRefus?.trim()) {
      return error(res, 400, 'Un motif est obligatoire pour refuser un sinistre', 'MOTIF_REQUIS');
    }
    if (statut === 'rembourse' && !montantRembourse) {
      return error(res, 400, 'Précisez le montant remboursé', 'MONTANT_REQUIS');
    }

    try {
      const sinistre = await prisma.sinistre.update({
        where: { id: req.params.id },
        data: {
          statut,
          montantRembourse: montantRembourse ? BigInt(montantRembourse) : undefined,
          motifRefus: statut === 'refuse' ? motifRefus : null,
          referencePartenaire,
        },
      });
      ok(res, sinistre);
    } catch (e) {
      interne(res, e, 'assurances/traitement-sinistre');
    }
  }));

  // ─── Versements au partenaire ─────────────────────────────────────────────

  r.get('/versements', exigerRole(ROLES.DIRECTION_GENERALE), asyncHandler(async (req, res) => {
    try {
      const versements = await prisma.versementPartenaire.findMany({
        include: { souscription: { include: { produit: true } } },
        orderBy: { dateVersement: 'desc' },
        take: 200,
      });
      ok(res, versements);
    } catch (e) {
      interne(res, e, 'assurances/versements');
    }
  }));

  // Récapitulatif des sommes dues à chaque partenaire.
  r.get('/a-reverser', exigerRole(ROLES.DIRECTION_GENERALE), asyncHandler(async (_req, res) => {
    try {
      const actives = await prisma.souscriptionAssurance.findMany({
        where: { statut: 'active' },
        include: { produit: true, versements: true },
      });

      const parPartenaire = {};
      for (const s of actives) {
        const nom = s.produit.partenaire;
        parPartenaire[nom] ??= { partenaire: nom, souscriptions: 0, duMensuel: 0n, dejaVerse: 0n };
        parPartenaire[nom].souscriptions++;
        parPartenaire[nom].duMensuel += s.montantPartenaire;
        parPartenaire[nom].dejaVerse += s.versements.reduce((t, v) => t + v.montant, 0n);
      }

      ok(res, Object.values(parPartenaire));
    } catch (e) {
      interne(res, e, 'assurances/a-reverser');
    }
  }));

  return r;
}

const app = express();
app.use(express.json({ limit: '1mb' }));

app.get('/sante', (_req, res) => res.json({ service: 'assurances', statut: 'ok' }));
app.use('/assurances', routes());
app.use(gestionnaireErreurs);

const port = process.env.PORT || 8087;
const serveur = app.listen(port, () => {
  console.log(`assurances service listening on :${port}`);
});

for (const signal of ['SIGTERM', 'SIGINT']) {
  process.on(signal, () => {
    serveur.close(async () => {
      await prisma.$disconnect();
      process.exit(0);
    });
  });
}
