/**
 * Point d'entrée du code partagé par les services Node.js de MyMOFI.
 *
 * Réexporte l'organisation (agences, rôles, seuils) et les middlewares
 * communs (authentification, validation, réponses normalisées).
 */

export * from './organisation.js';
export * from './middleware.js';
