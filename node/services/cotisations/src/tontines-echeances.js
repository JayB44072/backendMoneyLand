import {
  crediterCompteSysteme, debiterCompteSysteme, crediterCoffreAgence, notifier,
  ErreurService,
} from '../../../shared/services.js';
import { formaterFcfa } from '../../../shared/organisation.js';
import { demarrerTontine, prochaineEcheance, messageSysteme } from './tontines.js';

/**
 * Traitement calendaire des tontines.
 *
 * Deux échéances rythment la vie d'une tontine, et aucune ne dépend d'une
 * action humaine : la fin du délai d'invitation, qui déclenche le démarrage, et
 * la fin de chaque tour, qui déclenche le versement de la cagnotte et les
 * pénalités. Les confier à un geste du créateur reviendrait à lui laisser
 * décider quand ses propres retards sont sanctionnés.
 *
 * Le balayage est rejouable : chaque étape vérifie l'état avant d'agir, si
 * bien qu'un passage interrompu reprend sans doubler un versement.
 */

/** Marge avant de considérer un tour comme échu, pour absorber les décalages d'horloge. */
const MARGE_MS = 60_000;

export function demarrerBalayageTontines(prisma, { intervalleMs = 15 * 60_000 } = {}) {
  const passer = () => balayer(prisma).catch(e =>
    console.error('tontines: sweep failed:', e.message));

  // Premier passage peu après le démarrage : il rattrape ce qui a échu pendant
  // que le service était arrêté.
  setTimeout(passer, 20_000);
  const minuteur = setInterval(passer, intervalleMs);
  minuteur.unref?.();
  return minuteur;
}

export async function balayer(prisma) {
  await demarrerCellesDontLeDelaiEstEcoule(prisma);
  await cloturerToursEchus(prisma);
}

// ─── Démarrage après expiration du délai d'invitation ───────────────────────

async function demarrerCellesDontLeDelaiEstEcoule(prisma) {
  const echues = await prisma.tontine.findMany({
    where: {
      statut: 'en_attente',
      invitationsJusqua: { lt: new Date(Date.now() - MARGE_MS) },
    },
    select: { id: true, nom: true },
    take: 100,
  });

  for (const t of echues) {
    try {
      const resultat = await prisma.$transaction(tx => demarrerTontine(tx, t.id));
      if (!resultat) continue;
      if (resultat.annulee) {
        console.log(`tontine ${t.id} cancelled: fewer than 2 members accepted`);
      } else {
        console.log(`tontine ${t.id} started with ${resultat.tontine.nombreMembres} members`
          + (resultat.exclus ? `, ${resultat.exclus} excluded` : ''));
      }
    } catch (e) {
      console.error(`tontine ${t.id} start failed:`, e.message);
    }
  }
}

// ─── Clôture d'un tour échu ─────────────────────────────────────────────────

async function cloturerToursEchus(prisma) {
  const echues = await prisma.tontine.findMany({
    where: {
      statut: 'active',
      echeanceTour: { lt: new Date(Date.now() - MARGE_MS) },
    },
    include: { membres: { orderBy: { ordreReception: 'asc' } } },
    take: 50,
  });

  for (const tontine of echues) {
    try {
      await cloturerTour(prisma, tontine);
    } catch (e) {
      console.error(`tontine ${tontine.id} tour close failed:`, e.message);
    }
  }
}

async function cloturerTour(prisma, tontine) {
  const tour = tontine.tourActuel;
  const mise = Number(tontine.miseParTour);

  const cotisations = await prisma.cotisationTontine.findMany({
    where: { tontineId: tontine.id, numeroTour: tour },
  });
  const payeurs = new Set(
    cotisations.filter(c => c.statut === 'paye').map(c => c.membreId),
  );

  const aLHeure = tontine.membres.filter(m => payeurs.has(m.id));
  const enRetard = tontine.membres.filter(m => !payeurs.has(m.id));

  // ── Pénalités ────────────────────────────────────────────────────────────
  // Le retardataire supporte une pénalité assise sur la mise. Elle se partage
  // entre ceux qui ont payé à temps — c'est ce qui lui donne son sens — et
  // l'agence qui tient le groupe.
  const penalite = Math.round((mise * tontine.tauxPenalite) / 100);
  const partMembres = Math.round((mise * tontine.tauxPartMembres) / 100);
  const partAgence = penalite - partMembres;

  let cagnotteRepartie = 0;

  for (const membre of enRetard) {
    let ligne = await prisma.penaliteTontine.findFirst({
      where: { tontineId: tontine.id, membreId: membre.id, numeroTour: tour },
    });

    if (!ligne) {
      ligne = await prisma.penaliteTontine.create({
        data: {
          tontineId: tontine.id,
          membreId: membre.id,
          numeroTour: tour,
          montant: BigInt(penalite),
          partMembres: BigInt(partMembres),
          partAgence: BigInt(partAgence),
        },
      });
    }
    // Une pénalité déjà prélevée ne l'est pas deux fois, même si le balayage
    // repasse sur le même tour.
    if (ligne.preleveLe) continue;

    // Rien n'est redistribué avant d'avoir été encaissé : partager une somme
    // que le retardataire n'a pas versée créerait de l'argent.
    try {
      await prelever(prisma, {
        clientId: membre.clientId,
        montant: penalite,
        description: `Pénalité de retard — tontine ${tontine.nom}, tour ${tour}`,
        cle: `tontine-penalite-debit-${tontine.id}-${tour}-${membre.id}`,
      });
    } catch (e) {
      // Solde insuffisant ou compte inactif : la dette reste inscrite et sera
      // reprélevée au prochain passage.
      console.error(`tontine ${tontine.id} penalty debit failed for ${membre.id}:`, e.message);
      continue;
    }

    await prisma.penaliteTontine.update({
      where: { id: ligne.id },
      data: { preleveLe: new Date() },
    });

    notifier({
      utilisateurId: membre.clientId,
      titre: 'Pénalité de retard prélevée',
      message: `Votre cotisation du tour ${tour} de « ${tontine.nom} » n'a pas été réglée `
        + `à l'échéance. Une pénalité de ${penalite.toLocaleString('fr-FR')} FCFA a été `
        + 'prélevée, conformément aux clauses que vous avez acceptées.',
      type: 'epargne',
      cibleId: tontine.id,
      lien: '/tontine-detail',
    });

    // La part de l'agence est un produit : elle rejoint son coffre.
    try {
      await crediterCoffreAgence({
        agenceCode: tontine.agenceCode,
        montant: partAgence,
        motif: `Pénalité tontine ${tontine.nom} — tour ${tour}`,
        origine: 'tontine_penalite',
        cleIdempotence: `tontine-penalite-agence-${tontine.id}-${tour}-${membre.id}`,
      });
    } catch (e) {
      console.error(`tontine ${tontine.id} agency share failed:`, e.message);
    }

    cagnotteRepartie += partMembres;
  }

  // ── Versement de la cagnotte au bénéficiaire du tour ─────────────────────
  const beneficiaire = tontine.membres.find(m => m.ordreReception === tour);
  const cagnotte = aLHeure.length * mise;

  if (beneficiaire && cagnotte > 0) {
    try {
      await crediterCompteMembre(prisma, {
        clientId: beneficiaire.clientId,
        montant: cagnotte,
        description: `Cagnotte tontine ${tontine.nom} — tour ${tour}`,
        cle: `tontine-cagnotte-${tontine.id}-${tour}`,
      });
    } catch (e) {
      console.error(`tontine ${tontine.id} payout failed:`, e.message);
      // Sans versement, le tour n'est pas clos : il sera retenté au prochain
      // passage plutôt que d'avancer en laissant le bénéficiaire lésé.
      return;
    }
    await prisma.membreTontine.update({
      where: { id: beneficiaire.id },
      data: { aRecu: true },
    });

    notifier({
      utilisateurId: beneficiaire.clientId,
      titre: 'Cagnotte de tontine reçue',
      message: `La cagnotte du tour ${tour} de « ${tontine.nom} », soit `
        + `${cagnotte.toLocaleString('fr-FR')} FCFA, a été versée sur votre compte.`,
      type: 'epargne',
      cibleId: tontine.id,
      lien: '/tontine-detail',
    });
  }

  // ── Redistribution des pénalités aux membres à jour ──────────────────────
  if (cagnotteRepartie > 0 && aLHeure.length > 0) {
    const partChacun = Math.floor(cagnotteRepartie / aLHeure.length);
    if (partChacun > 0) {
      for (const membre of aLHeure) {
        try {
          await crediterCompteMembre(prisma, {
            clientId: membre.clientId,
            montant: partChacun,
            description: `Part de pénalité — tontine ${tontine.nom}, tour ${tour}`,
            cle: `tontine-penalite-${tontine.id}-${tour}-${membre.id}`,
          });
        } catch (e) {
          console.error(`tontine ${tontine.id} penalty share failed for ${membre.id}:`, e.message);
        }
      }
    }
    await prisma.penaliteTontine.updateMany({
      where: { tontineId: tontine.id, numeroTour: tour, repartieLe: null },
      data: { repartieLe: new Date() },
    });
  }

  // ── Tour suivant, ou fin du cycle ────────────────────────────────────────
  const dernierTour = tour >= tontine.nombreMembres;
  await prisma.tontine.update({
    where: { id: tontine.id },
    data: dernierTour
      ? { statut: 'terminee', echeanceTour: null }
      : {
          tourActuel: tour + 1,
          echeanceTour: prochaineEcheance(tontine.frequence),
        },
  });

  // Le fil du groupe garde la trace de ce qui s'est passé au tour. Sans elle,
  // un membre qui conteste une pénalité trois mois plus tard n'a rien à
  // opposer qu'une notification qu'il a peut-être effacée.
  await messageSysteme(prisma, tontine.id,
    `Tour ${tour} clôturé : ${aLHeure.length} cotisation${aLHeure.length > 1 ? 's' : ''} `
    + `à l'heure, ${enRetard.length} en retard. `
    + (cagnotte > 0 ? `Cagnotte versée : ${formaterFcfa(cagnotte)}. ` : '')
    + (dernierTour ? 'Cycle terminé.' : `Le tour ${tour + 1} est ouvert.`));

  console.log(
    `tontine ${tontine.id} tour ${tour} closed: ${aLHeure.length} paid, `
    + `${enRetard.length} late, payout ${cagnotte}`,
  );
}

/**
 * Crédite le compte actif d'un membre.
 *
 * Le service Cotisations ne connaît pas les comptes bancaires : il demande au
 * service Comptes lequel est actif, puis passe par le service Transactions
 * pour le mouvement. Aucun solde n'est touché ici.
 */
async function crediterCompteMembre(prisma, { clientId, montant, description, cle }) {
  const compteId = await compteActifDe(prisma, clientId);
  if (!compteId) {
    throw new ErreurService(404,
      "Aucun compte actif pour ce membre", 'COMPTE_INTROUVABLE');
  }
  return crediterCompteSysteme({
    compteId,
    montant,
    description,
    origine: cle.startsWith('tontine-cagnotte') ? 'tontine_cagnotte' : 'tontine_penalite',
    cleIdempotence: cle,
  });
}

/** Prélève sur le compte actif d'un membre. */
async function prelever(prisma, { clientId, montant, description, cle }) {
  const compteId = await compteActifDe(prisma, clientId);
  if (!compteId) {
    throw new ErreurService(404, "Aucun compte actif pour ce membre", 'COMPTE_INTROUVABLE');
  }
  return debiterCompteSysteme({
    compteId, montant, description,
    origine: 'tontine_penalite',
    cleIdempotence: cle,
  });
}

async function compteActifDe(prisma, clientId) {
  const lignes = await prisma.$queryRawUnsafe(
    `SELECT id FROM comptes.comptes_bancaires
     WHERE utilisateur_id = $1::uuid AND statut = 'actif'
     ORDER BY created_at LIMIT 1`,
    clientId,
  );
  return lignes?.[0]?.id ?? null;
}
