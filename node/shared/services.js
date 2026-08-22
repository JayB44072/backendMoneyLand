/**
 * Appels de service à service.
 *
 * Les services Node non financiers ne touchent jamais un solde eux-mêmes :
 * toute écriture d'argent passe par le service Transactions, seul détenteur
 * des garanties transactionnelles (verrou sur le compte, mouvement de coffre,
 * journal d'audit, file de synchronisation). Dupliquer cette logique ici
 * reviendrait à créer une seconde vérité sur l'argent.
 *
 * Le jeton de l'appelant est retransmis tel quel : c'est lui qui porte
 * l'identité et le rôle, et c'est le service Transactions qui vérifie qu'un
 * client ne débite que son propre compte. Fabriquer un jeton de service ici
 * contournerait ce contrôle.
 */

const URL_TRANSACTIONS = process.env.URL_TRANSACTIONS || 'http://localhost:8083';

/** Erreur portant un message déjà rédigé pour l'utilisateur final. */
export class ErreurService extends Error {
  constructor(statut, message, code) {
    super(message);
    this.statut = statut;
    this.code = code;
  }
}

async function appeler(chemin, { methode = 'POST', corps, jeton, cleIdempotence, secretInterne }) {
  const entetes = { 'content-type': 'application/json' };
  if (jeton) entetes.authorization = jeton;
  if (secretInterne) entetes['x-secret-interne'] = secretInterne;
  // Une cotisation rejouée après une coupure ne doit produire qu'un seul débit.
  if (cleIdempotence) entetes['idempotency-key'] = cleIdempotence;

  let reponse;
  try {
    reponse = await fetch(`${URL_TRANSACTIONS}${chemin}`, {
      method: methode,
      headers: entetes,
      body: corps ? JSON.stringify(corps) : undefined,
      signal: AbortSignal.timeout(20_000),
    });
  } catch (e) {
    throw new ErreurService(503,
      "Le service des opérations est momentanément indisponible. Réessayez dans un instant.",
      'SERVICE_INDISPONIBLE');
  }

  const brut = await reponse.text();
  let charge;
  try {
    charge = brut ? JSON.parse(brut) : {};
  } catch {
    charge = {};
  }

  if (!reponse.ok) {
    // Le message du service Transactions est déjà rédigé pour l'utilisateur :
    // le remplacer par un texte générique perdrait l'explication utile
    // (« solde insuffisant », « compte inactif »…).
    throw new ErreurService(
      reponse.status,
      charge.message || "L'opération n'a pas pu être enregistrée.",
      charge.code || 'ECHEC_OPERATION',
    );
  }

  return charge.donnees ?? charge;
}

const URL_CONFIG = process.env.URL_CONFIG || 'http://localhost:8088';

/**
 * Adresse une notification à un sociétaire.
 *
 * Ne lève jamais : une notification perdue est regrettable, mais elle ne doit
 * pas faire échouer l'opération métier qu'elle annonce. Un membre qui a bien
 * cotisé ne doit pas voir sa cotisation refusée parce que le service de
 * notification était injoignable.
 */
export async function notifier({ utilisateurId, titre, message, type = 'information', cibleId, lien }) {
  try {
    await fetch(`${URL_CONFIG}/notifications/interne`, {
      method: 'POST',
      headers: {
        'content-type': 'application/json',
        'x-interne-secret': process.env.INTERNE_SECRET || 'mymofi-interne-dev',
      },
      body: JSON.stringify({ utilisateurId, titre, message, type, cibleId, lien }),
      signal: AbortSignal.timeout(8_000),
    });
  } catch (e) {
    console.error('notification failed:', e.message);
  }
}

/** Débite un compte. Le porteur du jeton doit en être le titulaire. */
export function debiterCompte({ compteId, montant, description, jeton, cleIdempotence }) {
  return appeler('/transactions/retrait', {
    corps: { compteId, montant, description },
    jeton,
    cleIdempotence,
  });
}

/** Crédite un compte, à la demande d'un utilisateur identifié. */
export function crediterCompte({ compteId, montant, description, jeton, cleIdempotence }) {
  return appeler('/transactions/depot', {
    corps: { compteId, montant, description },
    jeton,
    cleIdempotence,
  });
}

/**
 * Crédite un compte à l'initiative du système, sans session d'utilisateur.
 *
 * Réservé aux versements que personne ne déclenche : cagnotte de tontine
 * arrivée à échéance, part de pénalité redistribuée. La route est interne au
 * réseau des services et protégée par un secret partagé — la Gateway refuse
 * tout chemin « /interne », elle n'est donc jamais joignable depuis une
 * application.
 */
export function crediterCompteSysteme({ compteId, montant, description, origine, cleIdempotence }) {
  const secret = process.env.SECRET_INTERNE;
  if (!secret) {
    throw new ErreurService(503,
      "Les versements automatiques ne sont pas configurés sur ce serveur.",
      'SECRET_INTERNE_ABSENT');
  }
  return appeler('/interne/mouvements/credit', {
    corps: { compteId, montant, description, origine },
    secretInterne: secret,
    cleIdempotence,
  });
}

/**
 * Prélève une somme à l'initiative du système.
 *
 * Sert aux pénalités de tontine : le retardataire les supporte sans qu'aucun
 * agent n'ait à les saisir. Échoue si le solde ne couvre pas la somme — un
 * compte ne passe jamais en négatif.
 */
export function debiterCompteSysteme({ compteId, montant, description, origine, cleIdempotence }) {
  const secret = process.env.SECRET_INTERNE;
  if (!secret) {
    throw new ErreurService(503,
      "Les prélèvements automatiques ne sont pas configurés sur ce serveur.",
      'SECRET_INTERNE_ABSENT');
  }
  return appeler('/interne/mouvements/debit', {
    corps: { compteId, montant, description, origine },
    secretInterne: secret,
    cleIdempotence,
  });
}

/** Verse à une agence un revenu qui lui revient — part des pénalités, frais. */
export function crediterCoffreAgence({ agenceCode, montant, motif, origine, cleIdempotence }) {
  const secret = process.env.SECRET_INTERNE;
  if (!secret) {
    throw new ErreurService(503,
      "Les produits d'agence ne sont pas configurés sur ce serveur.",
      'SECRET_INTERNE_ABSENT');
  }
  return appeler(`/interne/coffres/${encodeURIComponent(agenceCode)}/produit`, {
    corps: { montant, motif, origine },
    secretInterne: secret,
    cleIdempotence,
  });
}
