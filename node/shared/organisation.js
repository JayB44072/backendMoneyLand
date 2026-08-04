/**
 * Source de vérité de l'organisation MoneyLand Finances, côté Node.js.
 *
 * Reflète shared/go/organisation/organisation.go, desktop/src/partage et
 * mobile/.../constants/organisation.ts — les quatre doivent rester alignés.
 */

export const APP_NOM = 'MyMOFI';
export const INSTITUTION_NOM = 'MoneyLand Finances';
export const INSTITUTION_SLOGAN = 'Votre partenaire financier';
export const EMAIL_ENTREPRISE = 'moneyland@gmail.com';
export const SITE_WEB = 'www.moneylandfinances.com';

// ─── Réseau d'agences ────────────────────────────────────────────────────────

export const AGENCES = [
  { code: 'DLA',  nom: 'Agence Douala',       ville: 'Douala',       lieu: 'Immeuble Sky Hotel',      telephone: '+237 672 71 69 18', type: 'siege',  statut: 'ouverte' },
  { code: 'LOUM', nom: 'Agence Loum',         ville: 'Loum',         lieu: 'Carrefour Ngodi',         telephone: '+237 681 13 30 24', type: 'agence', statut: 'ouverte' },
  { code: 'KRB',  nom: 'Agence Kribi',        ville: 'Kribi',        lieu: 'Immeuble Atlantic Hotel', telephone: '+237 691 66 79 87', type: 'agence', statut: 'ouverte' },
  { code: 'BSA',  nom: 'Agence Bansoa',       ville: 'Bansoa',       lieu: 'Chefferie, Marché',       telephone: '+237 672 39 59 29', type: 'agence', statut: 'ouverte' },
  { code: 'PKM',  nom: 'Agence Penka-Michel', ville: 'Penka-Michel', lieu: 'Centre Urbain',           telephone: '+237 670 65 70 49', type: 'agence', statut: 'ouverte' },
  { code: 'BLS',  nom: 'Agence Balessing',    ville: 'Balessing',    lieu: 'Carrefour',               telephone: '+237 656 23 12 12', type: 'agence', statut: 'ouverte' },
];

export const SIEGE = AGENCES.find(a => a.type === 'siege');

export function agenceParCode(code) {
  return AGENCES.find(a => a.code === code);
}

export function codeAgenceValide(code) {
  return AGENCES.some(a => a.code === code);
}

// ─── Rôles ───────────────────────────────────────────────────────────────────

export const ROLES = {
  DIRECTION_GENERALE: 'direction_generale',
  DIRECTEUR_AGENCE: 'directeur_agence',
  REPRESENTANT_DIRECTEUR: 'representant_directeur',
  COMITE_CREDIT_AGENCE: 'comite_credit_agence',
  COMITE_CREDIT_GENERAL: 'comite_credit_general',
  GUICHETIERE: 'guichetiere',
  CAISSIERE: 'caissiere',
  AGENT_COLLECTE: 'agent_collecte',
  CLIENT: 'client',
};

export const LIBELLE_ROLE = {
  direction_generale: 'Direction Générale',
  directeur_agence: "Directeur / Chef d'agence",
  representant_directeur: 'Représentant du directeur',
  comite_credit_agence: "Comité de crédit d'agence",
  comite_credit_general: 'Comité de crédit général',
  guichetiere: 'Guichetière',
  caissiere: 'Caissière',
  agent_collecte: 'Agent de collecte',
  client: 'Client',
};

/** Rôles ayant une vue sur l'ensemble du réseau, pas seulement leur agence. */
export const ROLES_RESEAU = [ROLES.DIRECTION_GENERALE, ROLES.COMITE_CREDIT_GENERAL];

export function voitToutLeReseau(role) {
  return ROLES_RESEAU.includes(role);
}

// ─── Seuils (valeurs de repli) ───────────────────────────────────────────────
// La source réelle est preferences.configuration_systeme.

export const SEUIL_RETRAIT_VALIDATION_DG = 500_000;
export const SEUIL_CREDIT_COMITE_GENERAL = 1_000_000;

export const TAUX_EPARGNE = {
  classique: 5.0,
  a_terme: 8.0,
};

export const VALEUR_PART_SOCIALE = 1_000;
export const TAUX_COMMISSION_PARTS = 0.0;

// ─── Produits de compte ──────────────────────────────────────────────────────

/** Conditions d'adhésion — plaquette commerciale officielle. */
export const CONDITIONS_ADHESION = {
  EAV: { code: 'EAV', libelle: "Compte d'épargne classique",              montantTotal:  8_900, fraisAdhesion: 2_500, partSocialeMin:  1_000, fondsSolidarite:   400, minimumEnCompte:  5_000 },
  EAT: { code: 'EAT', libelle: "Compte d'épargne à terme",                montantTotal:  8_900, fraisAdhesion: 2_500, partSocialeMin:  1_000, fondsSolidarite:   400, minimumEnCompte:  5_000 },
  EAP: { code: 'EAP', libelle: "Compte d'épargne à périodicité / tontine", montantTotal:  8_900, fraisAdhesion: 2_500, partSocialeMin:  1_000, fondsSolidarite:   400, minimumEnCompte:  5_000 },
  CC:  { code: 'CC',  libelle: 'Compte chèque',                            montantTotal:  3_900, fraisAdhesion: 2_500, partSocialeMin:  1_000, fondsSolidarite:   400, minimumEnCompte:  5_000 },
  CS:  { code: 'CS',  libelle: 'Compte salaire / virement salaire',        montantTotal:  3_900, fraisAdhesion: 2_500, partSocialeMin:  1_000, fondsSolidarite:   400, minimumEnCompte:  5_000 },
  CA:  { code: 'CA',  libelle: 'Compte association / GIC',                 montantTotal: 29_000, fraisAdhesion: 5_000, partSocialeMin: 10_000, fondsSolidarite: 4_000, minimumEnCompte: 10_000 },
  CE:  { code: 'CE',  libelle: 'Compte entreprise',                        montantTotal: 24_000, fraisAdhesion: 5_000, partSocialeMin: 10_000, fondsSolidarite: 4_000, minimumEnCompte:  5_000 },
};

export const PART_SOCIALE_MEMBRE_COMPLETE = 14_000;

// ─── Assurances ──────────────────────────────────────────────────────────────

export const TYPES_ASSURANCE = [
  'Automobile', 'Transport', 'Maladie', 'Vie', 'Retraite', 'Incendie',
  'Héritage', 'Voyage', 'Décès', 'Responsabilité Civile', 'Accident Individuel',
];

// ─── Formatage ───────────────────────────────────────────────────────────────

/** Formate un montant en FCFA : 8900 → « 8 900 FCFA ». */
export function formaterFcfa(montant) {
  return `${Number(montant).toLocaleString('fr-FR')} FCFA`;
}
