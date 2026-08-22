import { Router } from 'express';
import { z } from 'zod';

import {
  authentifier, exigerRole, valider, ok, cree, error, interne, asyncHandler,
} from '../../../shared/middleware.js';
import { ROLES, formaterFcfa, voitToutLeReseau } from '../../../shared/organisation.js';
import { debiterCompte, notifier, ErreurService } from '../../../shared/services.js';
import { ErreurMetier } from './epargnes.js';

/**
 * Tontines.
 *
 * Une tontine est un engagement entre personnes, pas un produit qu'on souscrit
 * seul. Trois règles en découlent, et elles structurent tout ce fichier :
 *
 *  1. Nul n'y entre sans avoir accepté ses clauses. Le créateur invite, chaque
 *     invité dispose d'un jour pour se prononcer, et la tontine démarre avec
 *     ceux qui ont accepté.
 *  2. Chacun cotise pour lui-même, depuis son propre téléphone et sur le compte
 *     qu'il choisit. Personne ne peut cotiser à la place d'un autre : ce serait
 *     engager l'argent d'autrui.
 *  3. La cagnotte revient au bénéficiaire à la date d'échéance, jamais avant —
 *     même si tout le monde a déjà payé. Le calendrier fait foi.
 */

const uuid = z.string().uuid('Identifiant invalide');

/** Délai laissé aux invités pour accepter ou refuser. */
const DELAI_INVITATION_HEURES = 24;

const schemaTontine = z.object({
  nom: z.string().min(3, 'Le nom doit faire au moins 3 caractères').max(150),
  createurId: uuid,
  miseParTour: z.number().int().positive('La mise doit être supérieure à zéro'),
  frequence: z.enum(['hebdo', 'mensuel']).default('mensuel'),
  membresIds: z.array(uuid).min(2, 'Une tontine réunit au moins 2 membres').max(50),
});

const schemaReponse = z.object({
  reponse: z.enum(['accepte', 'refuse'], {
    message: "La réponse doit être « accepte » ou « refuse »",
  }),
});

const schemaCotisation = z.object({
  compteId: uuid,
});

const schemaMessage = z.object({
  texte: z.string().trim().min(1, 'Le message est vide').max(1000,
    'Un message ne peut dépasser 1000 caractères'),
});

/**
 * Produit exigé de chaque membre.
 *
 * Une tontine ne fonctionne que si chacun peut être débité au tour venu, et
 * repayé quand vient le sien. L'épargne bloquée ou les parts sociales ne s'y
 * prêtent pas : seul le compte chèque autorise les mouvements libres dans les
 * deux sens.
 */
const PRODUIT_EXIGE = 'CC';

const gestion = exigerRole(
  ROLES.CLIENT, ROLES.GUICHETIERE, ROLES.CAISSIERE,
  ROLES.DIRECTEUR_AGENCE, ROLES.REPRESENTANT_DIRECTEUR, ROLES.DIRECTION_GENERALE,
);

/** Durée d'un tour, exprimée en millisecondes. */
function dureeTour(frequence) {
  return frequence === 'hebdo' ? 7 * 86_400_000 : 30 * 86_400_000;
}

/**
 * Attache à chaque membre le nom de la personne.
 *
 * Le service Cotisations ne stocke que des identifiants. Plutôt que d'ouvrir
 * au mobile une recherche libre dans le fichier des sociétaires — qui
 * permettrait de sonder qui est client —, le serveur ne révèle que les noms
 * des membres du groupe auquel l'appelant appartient déjà.
 */
async function ajouterNoms(prisma, tontines) {
  const liste = Array.isArray(tontines) ? tontines : [tontines];
  const ids = [...new Set(liste.flatMap(t => (t.membres ?? []).map(m => m.clientId)))];
  if (ids.length === 0) return tontines;

  const lignes = await prisma.$queryRawUnsafe(
    `SELECT id::text, prenom, nom FROM auth.utilisateurs WHERE id = ANY($1::uuid[])`,
    ids,
  );
  const parId = new Map(lignes.map(l => [l.id, `${l.prenom} ${l.nom}`.trim()]));

  for (const t of liste) {
    for (const m of t.membres ?? []) {
      m.nom = parId.get(m.clientId) ?? 'Membre';
    }
  }
  return tontines;
}

function prochaineEcheance(frequence, depuis = new Date()) {
  return new Date(depuis.getTime() + dureeTour(frequence));
}

/** Nom affichable d'un sociétaire, ou « Un membre » si le nom manque. */
async function nomDe(prisma, id) {
  try {
    const [l] = await prisma.$queryRawUnsafe(
      'SELECT prenom, nom FROM auth.utilisateurs WHERE id = $1::uuid', id);
    return l ? `${l.prenom} ${l.nom}`.trim() : 'Un membre';
  } catch {
    return 'Un membre';
  }
}

/**
 * Dépose une trace dans le fil du groupe.
 *
 * Volontairement silencieuse en cas d'échec : un fil de discussion muet est
 * regrettable, mais il ne doit jamais faire échouer le versement ou la
 * réponse à une invitation qui l'a déclenché.
 */
async function messageSysteme(prisma, tontineId, texte) {
  try {
    await prisma.messageTontine.create({
      data: { tontineId, auteurId: null, systeme: true, texte },
    });
  } catch { /* le fil n'est pas critique */ }
}

/**
 * Écarte les invités qui ne pourraient pas tenir leur engagement.
 *
 * Inviter quelqu'un sans compte chèque actif, c'est bâtir un groupe qui se
 * cassera au premier tour : la cotisation ne pourra pas être débitée, la
 * pénalité non plus, et la cagnotte de ce membre n'aura nulle part où être
 * versée. Le refus doit donc arriver à la création, pas à l'échéance.
 *
 * Un client suspendu ou fermé est écarté pour la même raison : ses comptes ne
 * bougeront plus.
 *
 * Renvoie les noms des personnes concernées, pour que le créateur sache qui
 * retirer de sa liste plutôt que de deviner.
 */
async function invitesInaptes(prisma, ids) {
  if (ids.length === 0) return [];

  const lignes = await prisma.$queryRawUnsafe(
    `SELECT u.id::text AS id,
            u.prenom,
            u.nom,
            u.actif,
            (u.bloque_jusqua       IS NOT NULL AND u.bloque_jusqua       > NOW()) AS bloque,
            (u.lecture_seule_jusqua IS NOT NULL AND u.lecture_seule_jusqua > NOW()) AS restreint,
            COUNT(c.id) FILTER (
              WHERE c.type = $2 AND c.statut = 'actif'
            ) AS comptes_cheque
       FROM auth.utilisateurs u
       LEFT JOIN comptes.comptes_bancaires c ON c.utilisateur_id = u.id
      WHERE u.id = ANY($1::uuid[])
      GROUP BY u.id, u.prenom, u.nom, u.actif, u.bloque_jusqua, u.lecture_seule_jusqua`,
    ids, PRODUIT_EXIGE,
  );

  const trouves = new Set(lignes.map(l => l.id));
  const inaptes = [];

  for (const l of lignes) {
    const nom = `${l.prenom} ${l.nom}`.trim();
    if (!l.actif || l.bloque || l.restreint) {
      inaptes.push({ id: l.id, nom, motif: 'accès restreint' });
    } else if (Number(l.comptes_cheque) === 0) {
      inaptes.push({ id: l.id, nom, motif: 'aucun compte chèque actif' });
    }
  }

  // Un identifiant inconnu du fichier des sociétaires est tout aussi
  // bloquant : on ne monte pas un groupe autour de quelqu'un qui n'existe pas.
  for (const id of ids) {
    if (!trouves.has(id)) inaptes.push({ id, nom: 'Membre inconnu', motif: 'sociétaire introuvable' });
  }

  return inaptes;
}

/**
 * Démarre une tontine dont le délai d'invitation est écoulé.
 *
 * Les membres qui n'ont pas accepté sont écartés — un silence ne vaut pas
 * engagement. L'ordre de réception et la cagnotte sont recalculés sur les
 * seuls participants réels : conserver le nombre initial promettrait à chacun
 * une cagnotte que les cotisations ne couvriraient pas.
 */
async function demarrerTontine(tx, tontineId) {
  const tontine = await tx.tontine.findUnique({
    where: { id: tontineId },
    include: { membres: { orderBy: { createdAt: 'asc' } } },
  });
  if (!tontine || tontine.statut !== 'en_attente') return null;

  const acceptes = tontine.membres.filter(m => m.statutInvitation === 'accepte');

  // Une tontine à un seul participant n'a pas d'objet : il se verserait à
  // lui-même sa propre mise.
  if (acceptes.length < 2) {
    await tx.tontine.update({
      where: { id: tontineId },
      data: { statut: 'annulee' },
    });
    return { annulee: true, tontine };
  }

  // Les refus et les silences sortent définitivement du groupe.
  await tx.membreTontine.deleteMany({
    where: { tontineId, statutInvitation: { not: 'accepte' } },
  });

  for (const [i, membre] of acceptes.entries()) {
    await tx.membreTontine.update({
      where: { id: membre.id },
      data: { ordreReception: i + 1 },
    });
  }

  const misAJour = await tx.tontine.update({
    where: { id: tontineId },
    data: {
      statut: 'active',
      nombreMembres: acceptes.length,
      tourActuel: 1,
      echeanceTour: prochaineEcheance(tontine.frequence),
    },
    include: { membres: { orderBy: { ordreReception: 'asc' } } },
  });

  return { annulee: false, tontine: misAJour, exclus: tontine.membres.length - acceptes.length };
}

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
        include: { membres: true, cotisations: true },
        orderBy: { createdAt: 'desc' },
        take: 100,
      });
      ok(res, await ajouterNoms(prisma, tontines));
    } catch (e) {
      interne(res, e, 'tontines/liste');
    }
  }));

  // ─── Invitations en attente de réponse ────────────────────────────────────

  /**
   * Ce que le sociétaire doit trancher.
   *
   * Séparé de la liste générale : une invitation appelle une décision, alors
   * qu'une tontine en cours n'appelle qu'une consultation. Les mélanger
   * ferait passer la décision inaperçue.
   */
  r.get('/invitations', asyncHandler(async (req, res) => {
    try {
      const invitations = await prisma.membreTontine.findMany({
        where: {
          clientId: req.utilisateur.id,
          statutInvitation: 'en_attente',
          tontine: { statut: 'en_attente' },
        },
        include: { tontine: { include: { membres: true } } },
        orderBy: { inviteLe: 'desc' },
      });
      for (const inv of invitations) await ajouterNoms(prisma, inv.tontine);
      ok(res, invitations);
    } catch (e) {
      interne(res, e, 'tontines/invitations');
    }
  }));

  // ─── Création ─────────────────────────────────────────────────────────────

  r.post('/', gestion, valider(schemaTontine), asyncHandler(async (req, res) => {
    const { nom, createurId, miseParTour, frequence, membresIds } = req.data;

    try {
      // Contrôle d'aptitude hors transaction : il interroge deux autres
      // schémas et n'a aucune raison de tenir un verrou pendant ce temps.
      const uniques0 = [...new Set(membresIds)];
      const inaptes = await invitesInaptes(prisma, uniques0);
      if (inaptes.length > 0) {
        const details = inaptes.map(i => `${i.nom} (${i.motif})`).join(', ');
        return error(res, 400,
          `Chaque membre doit disposer d'un compte chèque actif. À revoir : ${details}.`,
          'MEMBRE_SANS_COMPTE_CHEQUE');
      }

      const tontine = await prisma.$transaction(async (tx) => {
        const uniques = [...new Set(membresIds)];
        if (uniques.length !== membresIds.length) {
          throw new ErreurMetier(400, 'Un même membre figure plusieurs fois', 'MEMBRE_DUPLIQUE');
        }
        if (!uniques.includes(createurId)) {
          throw new ErreurMetier(400,
            'Le créateur doit faire partie des membres', 'CREATEUR_ABSENT');
        }
        // Un client ne crée une tontine qu'en son propre nom : la porter au
        // nom d'un tiers l'engagerait sans son accord.
        if (req.utilisateur.role === ROLES.CLIENT && createurId !== req.utilisateur.id) {
          throw new ErreurMetier(403,
            'Vous ne pouvez créer une tontine qu\'en votre nom', 'NON_AUTORISE');
        }

        const creee = await tx.tontine.create({
          data: {
            nom,
            createurId,
            miseParTour: BigInt(miseParTour),
            frequence,
            nombreMembres: uniques.length,
            statut: 'en_attente',
            agenceCode: req.utilisateur.agenceCode,
            invitationsJusqua: new Date(Date.now() + DELAI_INVITATION_HEURES * 3_600_000),
          },
        });

        // L'ordre d'invitation fixe l'ordre de réception souhaité ; il sera
        // resserré au démarrage sur les seuls membres ayant accepté.
        await tx.membreTontine.createMany({
          data: uniques.map((clientId, i) => ({
            tontineId: creee.id,
            clientId,
            ordreReception: i + 1,
            // Le créateur a rédigé les clauses : les lui faire accepter
            // serait une formalité vide.
            statutInvitation: clientId === createurId ? 'accepte' : 'en_attente',
            reponduLe: clientId === createurId ? new Date() : null,
          })),
        });

        return tx.tontine.findUnique({
          where: { id: creee.id },
          include: { membres: true },
        });
      });

      // Chaque invité est prévenu : sans notification, l'invitation resterait
      // invisible et le délai d'un jour s'écoulerait pour rien.
      const mise = Number(tontine.miseParTour).toLocaleString('fr-FR');
      for (const m of tontine.membres) {
        if (m.clientId === createurId) continue;
        notifier({
          utilisateurId: m.clientId,
          titre: 'Invitation à une tontine',
          message: `Vous êtes invité à rejoindre « ${tontine.nom} » : ${mise} FCFA `
            + `${tontine.frequence === 'hebdo' ? 'par semaine' : 'par mois'}. `
            + "Vous avez un jour pour accepter ou refuser les clauses.",
          type: 'epargne',
          cibleId: tontine.id,
          lien: '/tontine-invitation',
        });
      }

      cree(res, tontine);
    } catch (e) {
      if (e instanceof ErreurMetier) return error(res, e.statut, e.message, e.code);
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
          penalites: { orderBy: { numeroTour: 'asc' } },
        },
      });
      if (!tontine) return error(res, 404, 'Tontine introuvable', 'TONTINE_INTROUVABLE');
      ok(res, await ajouterNoms(prisma, tontine));
    } catch (e) {
      interne(res, e, 'tontines/detail');
    }
  }));

  // ─── Réponse à une invitation ─────────────────────────────────────────────

  r.post('/:id/reponse', gestion, valider(schemaReponse), asyncHandler(async (req, res) => {
    const { reponse } = req.data;
    const tontineId = req.params.id;

    try {
      const resultat = await prisma.$transaction(async (tx) => {
        const tontine = await tx.tontine.findUnique({ where: { id: tontineId } });
        if (!tontine) throw new ErreurMetier(404, 'Tontine introuvable', 'TONTINE_INTROUVABLE');
        if (tontine.statut !== 'en_attente') {
          throw new ErreurMetier(400,
            "Cette tontine n'attend plus de réponse : elle a déjà démarré ou été annulée.",
            'DELAI_DEPASSE');
        }
        if (tontine.invitationsJusqua && new Date() > tontine.invitationsJusqua) {
          throw new ErreurMetier(400,
            'Le délai de réponse est écoulé.', 'DELAI_DEPASSE');
        }

        // Seul l'invité répond pour lui-même : accepter à la place d'un tiers
        // l'engagerait sur une mise récurrente.
        const membre = await tx.membreTontine.findFirst({
          where: { tontineId, clientId: req.utilisateur.id },
        });
        if (!membre) {
          throw new ErreurMetier(403,
            "Vous n'êtes pas invité à cette tontine", 'NON_INVITE');
        }
        if (membre.statutInvitation !== 'en_attente') {
          throw new ErreurMetier(400,
            'Vous avez déjà répondu à cette invitation', 'DEJA_REPONDU');
        }

        await tx.membreTontine.update({
          where: { id: membre.id },
          data: { statutInvitation: reponse, reponduLe: new Date() },
        });

        // Quand plus personne n'est attendu, inutile de laisser courir le
        // délai : la tontine peut démarrer immédiatement.
        const restants = await tx.membreTontine.count({
          where: { tontineId, statutInvitation: 'en_attente' },
        });
        if (restants === 0) {
          const demarrage = await demarrerTontine(tx, tontineId);
          return { reponse, demarrage, tontine, membre };
        }

        return { reponse, enAttente: restants, tontine, membre };
      });

      // Le créateur suit les réponses ; les membres apprennent le démarrage.
      const nomTontine = resultat.tontine.nom;
      const restants = resultat.enAttente ?? 0;

      // « Un membre a accepté » n'apprend rien au créateur qui en a invité
      // huit : il lui faut savoir qui, et combien manquent encore.
      const qui = await nomDe(prisma, req.utilisateur.id);
      const verbe = reponse === 'accepte' ? 'accepté' : 'refusé';

      notifier({
        utilisateurId: resultat.tontine.createurId,
        titre: reponse === 'accepte' ? 'Invitation acceptée' : 'Invitation refusée',
        message: `${qui} a ${verbe} de rejoindre « ${nomTontine} ». `
          + (restants > 0
            ? `${restants} réponse${restants > 1 ? 's' : ''} attendue${restants > 1 ? 's' : ''}.`
            : 'Toutes les réponses sont arrivées.'),
        type: 'epargne',
        cibleId: resultat.tontine.id,
        lien: '/tontine-detail',
      });

      // La même information est déposée dans le fil du groupe : les autres
      // membres voient ainsi le groupe se constituer sans être notifiés un
      // par un à chaque réponse.
      await messageSysteme(prisma, tontineId, `${qui} a ${verbe} l'invitation.`);

      if (resultat.demarrage && !resultat.demarrage.annulee) {
        await messageSysteme(prisma, tontineId,
          `La tontine démarre avec ${resultat.demarrage.tontine.nombreMembres} membres. `
          + 'Le tour 1 est ouvert.');
        for (const m of resultat.demarrage.tontine.membres) {
          notifier({
            utilisateurId: m.clientId,
            titre: 'La tontine démarre',
            message: `« ${nomTontine} » est active. Le premier tour est ouvert : `
              + "cotisez avant la date d'échéance pour éviter la pénalité.",
            type: 'epargne',
            cibleId: resultat.tontine.id,
            lien: '/tontine-detail',
          });
        }
      }

      ok(res, resultat);
    } catch (e) {
      if (e instanceof ErreurMetier) return error(res, e.statut, e.message, e.code);
      interne(res, e, 'tontines/reponse');
    }
  }));

  // ─── Cotisation ───────────────────────────────────────────────────────────

  /**
   * Le membre cotise pour lui-même, sur le compte qu'il désigne.
   *
   * Le débit part avant l'enregistrement : une cotisation inscrite sans que
   * l'argent ait bougé donnerait au bénéficiaire une cagnotte qui n'existe
   * pas. Si le débit échoue, rien n'est écrit.
   */
  r.post('/:id/cotisations', gestion, valider(schemaCotisation), asyncHandler(async (req, res) => {
    const { compteId } = req.data;
    const tontineId = req.params.id;

    try {
      const contexte = await prisma.$transaction(async (tx) => {
        const tontine = await tx.tontine.findUnique({ where: { id: tontineId } });
        if (!tontine) throw new ErreurMetier(404, 'Tontine introuvable', 'TONTINE_INTROUVABLE');
        if (tontine.statut !== 'active') {
          throw new ErreurMetier(400,
            tontine.statut === 'en_attente'
              ? "Cette tontine n'a pas encore démarré : tous les membres n'ont pas répondu."
              : "Cette tontine n'est plus active",
            'TONTINE_INACTIVE');
        }

        const membre = await tx.membreTontine.findFirst({
          where: { tontineId, clientId: req.utilisateur.id, statutInvitation: 'accepte' },
        });
        if (!membre) {
          throw new ErreurMetier(403,
            "Seuls les membres de cette tontine peuvent y cotiser", 'NON_MEMBRE');
        }

        const deja = await tx.cotisationTontine.findFirst({
          where: { tontineId, membreId: membre.id, numeroTour: tontine.tourActuel },
        });
        if (deja && deja.statut === 'paye') {
          throw new ErreurMetier(400,
            `Vous avez déjà cotisé pour le tour ${tontine.tourActuel}`, 'DEJA_COTISE');
        }

        return { tontine, membre, cotisationExistante: deja };
      });

      const { tontine, membre, cotisationExistante } = contexte;
      const montant = Number(tontine.miseParTour);

      // Débit réel, hors transaction de base : un appel réseau ne doit pas
      // maintenir un verrou ouvert sur la base.
      const debit = await debiterCompte({
        compteId,
        montant,
        description: `Cotisation tontine ${tontine.nom} — tour ${tontine.tourActuel}`,
        jeton: req.headers.authorization,
        cleIdempotence: `tontine-${tontineId}-${membre.id}-${tontine.tourActuel}`,
      });

      const donnees = {
        statut: 'paye',
        montant: BigInt(montant),
        compteDebiteId: compteId,
        referenceDebit: debit?.reference ?? null,
        payeLe: new Date(),
      };

      const cotisation = cotisationExistante
        ? await prisma.cotisationTontine.update({
            where: { id: cotisationExistante.id },
            data: donnees,
          })
        : await prisma.cotisationTontine.create({
            data: {
              tontineId,
              membreId: membre.id,
              numeroTour: tontine.tourActuel,
              ...donnees,
            },
          });

      await messageSysteme(prisma, tontineId,
        `${await nomDe(prisma, req.utilisateur.id)} a cotisé pour le tour ${tontine.tourActuel}.`);

      cree(res, cotisation);
    } catch (e) {
      if (e instanceof ErreurMetier) return error(res, e.statut, e.message, e.code);
      if (e instanceof ErreurService) return error(res, e.statut, e.message, e.code);
      interne(res, e, 'tontines/cotisation');
    }
  }));

  // ─── Fil de discussion ────────────────────────────────────────────────────

  /**
   * Vérifie que l'appelant a le droit de lire le fil.
   *
   * Le personnel d'agence y accède pour instruire une réclamation ; un client
   * n'y accède que s'il est membre. Un invité qui n'a pas encore répondu voit
   * le fil : il y trouve de quoi décider.
   */
  async function accesAuFil(prisma, tontineId, utilisateur) {
    if (utilisateur.role !== ROLES.CLIENT) return { lecture: true, ecriture: false };
    const membre = await prisma.membreTontine.findFirst({
      where: { tontineId, clientId: utilisateur.id },
    });
    if (!membre) return { lecture: false, ecriture: false };
    // Écrire engage le groupe : réservé à ceux qui en font partie.
    return { lecture: true, ecriture: membre.statutInvitation === 'accepte', membre };
  }

  r.get('/:id/messages', asyncHandler(async (req, res) => {
    try {
      const droit = await accesAuFil(prisma, req.params.id, req.utilisateur);
      if (!droit.lecture) {
        return error(res, 403, "Vous n'appartenez pas à cette tontine", 'NON_MEMBRE');
      }

      const messages = await prisma.messageTontine.findMany({
        where: { tontineId: req.params.id },
        orderBy: { createdAt: 'asc' },
        take: 300,
      });

      // Les noms sont joints ici plutôt que stockés : un sociétaire qui
      // corrige l'orthographe de son nom ne doit pas laisser l'ancienne
      // graphie figée dans tout l'historique.
      const auteurs = [...new Set(messages.map(m => m.auteurId).filter(Boolean))];
      const parId = new Map();
      if (auteurs.length > 0) {
        const lignes = await prisma.$queryRawUnsafe(
          'SELECT id::text, prenom, nom FROM auth.utilisateurs WHERE id = ANY($1::uuid[])',
          auteurs,
        );
        for (const l of lignes) parId.set(l.id, `${l.prenom} ${l.nom}`.trim());
      }

      ok(res, {
        peutEcrire: droit.ecriture,
        messages: messages.map(m => ({
          ...m,
          auteurNom: m.systeme ? null : (parId.get(m.auteurId) ?? 'Membre'),
          estMoi: m.auteurId === req.utilisateur.id,
        })),
      });
    } catch (e) {
      interne(res, e, 'tontines/messages');
    }
  }));

  r.post('/:id/messages', gestion, valider(schemaMessage), asyncHandler(async (req, res) => {
    try {
      const droit = await accesAuFil(prisma, req.params.id, req.utilisateur);
      if (!droit.ecriture) {
        return error(res, 403,
          droit.lecture
            ? "Acceptez d'abord l'invitation pour participer à la discussion"
            : "Vous n'appartenez pas à cette tontine",
          'NON_MEMBRE');
      }

      const message = await prisma.messageTontine.create({
        data: {
          tontineId: req.params.id,
          auteurId: req.utilisateur.id,
          texte: req.data.texte,
        },
      });

      const auteurNom = await nomDe(prisma, req.utilisateur.id);

      // Chaque membre est prévenu, sauf l'auteur : se notifier soi-même de ce
      // qu'on vient d'écrire n'apprend rien.
      const membres = await prisma.membreTontine.findMany({
        where: { tontineId: req.params.id, statutInvitation: 'accepte' },
      });
      const tontine = await prisma.tontine.findUnique({ where: { id: req.params.id } });

      // Une notification par membre et par message, jamais de regroupement :
      // sur un fil actif, deux messages fusionnés en un seul avis feraient
      // manquer le premier. Le type « information » les range dans le canal
      // général plutôt que dans celui des mouvements d'argent — un message
      // de groupe ne doit pas vibrer comme un débit.
      for (const m of membres) {
        if (m.clientId === req.utilisateur.id) continue;
        notifier({
          utilisateurId: m.clientId,
          titre: `Tontine « ${tontine?.nom ?? ''} »`,
          message: `${auteurNom} : ${req.data.texte.slice(0, 120)}`,
          type: 'information',
          cibleId: req.params.id,
          lien: '/tontine-detail',
        });
      }

      cree(res, { ...message, auteurNom, estMoi: true });
    } catch (e) {
      interne(res, e, 'tontines/message');
    }
  }));

  return r;
}

export { demarrerTontine, prochaineEcheance, messageSysteme, DELAI_INVITATION_HEURES };
