/**
 * Middlewares communs aux services Node.js : vérification du jeton, contrôle
 * de rôle, validation Zod et normalisation des réponses.
 *
 * Le jeton est signé par le service Auth (Go) ; on ne fait ici que le vérifier.
 */

import jwt from 'jsonwebtoken';

function secret() {
  const s = process.env.MYMOFI_JWT_SECRET;
  if (!s) {
    if (process.env.MYMOFI_ENV === 'production') {
      throw new Error('MYMOFI_JWT_SECRET is required in production');
    }
    return 'secret-de-developpement-a-ne-jamais-utiliser-en-production';
  }
  return s;
}

/**
 * Refuse toute requête sans jeton valide et dépose l'identité vérifiée dans
 * `req.utilisateur`. Le code agence vient du jeton, jamais du corps de la
 * requête : sinon un poste compromis agirait au nom d'une autre agence.
 */
export function authentifier(req, res, next) {
  const entete = req.headers.authorization;
  if (!entete?.startsWith('Bearer ')) {
    return error(res, 401, 'Authentification requise', 'NON_AUTHENTIFIE');
  }

  try {
    const claims = jwt.verify(entete.slice(7), secret(), { algorithms: ['HS256'] });
    req.utilisateur = {
      id: claims.uid,
      role: claims.role,
      agenceCode: claims.agence,
    };
    next();
  } catch {
    return error(res, 401, 'Session expirée, veuillez vous reconnecter', 'SESSION_EXPIREE');
  }
}

/** N'autorise que les rôles listés. À poser après `authentifier`. */
export function exigerRole(...roles) {
  return (req, res, next) => {
    if (!req.utilisateur || !roles.includes(req.utilisateur.role)) {
      return error(res, 403, 'Action non autorisée pour votre rôle', 'NON_AUTORISE');
    }
    next();
  };
}

/**
 * Valide le corps de la requête avec un schéma Zod. Le premier message
 * d'erreur est renvoyé tel quel : il est rédigé pour l'utilisateur final.
 */
export function valider(schema) {
  return (req, res, next) => {
    const analyse = schema.safeParse(req.body);
    if (!analyse.success) {
      const premier = analyse.error.issues[0];
      const path = premier.path.join('.');
      return error(
        res,
        400,
        path ? `${path} : ${premier.message}` : premier.message,
        'DONNEES_INVALIDES',
      );
    }
    req.data = analyse.data;
    next();
  };
}

/** Idem pour les paramètres de requête (query string). */
export function validerQuery(schema) {
  return (req, res, next) => {
    const analyse = schema.safeParse(req.query);
    if (!analyse.success) {
      const premier = analyse.error.issues[0];
      return error(res, 400, premier.message, 'DONNEES_INVALIDES');
    }
    req.filtres = analyse.data;
    next();
  };
}

// ─── Réponses ────────────────────────────────────────────────────────────────

export function error(res, statut, message, code) {
  return res.status(statut).json({ message, code });
}

export function ok(res, data) {
  return res.json(serialiser(data));
}

export function cree(res, data) {
  return res.status(201).json(serialiser(data));
}

/**
 * Journalise le détail technique et ne renvoie qu'un message neutre :
 * l'utilisateur n'a pas à connaître la structure de la base.
 */
export function interne(res, err, contexte) {
  console.error(`error [${contexte}]:`, err);
  return error(
    res,
    500,
    'Une erreur est survenue. Réessayez ou contactez le support.',
    'ERREUR_INTERNE',
  );
}

/**
 * Prisma renvoie les montants en BigInt, que JSON.stringify ne sait pas
 * sérialiser. On les convertit en nombres : les montants en FCFA restent très
 * en deçà de Number.MAX_SAFE_INTEGER.
 *
 * Les taux (DECIMAL en base) arrivent en instances Decimal.js — un objet
 * interne {s,e,d} que JSON.stringify sérialiserait tel quel si on ne le
 * convertissait pas explicitement en nombre avant la récursion générique.
 */
export function serialiser(valeur) {
  if (typeof valeur === 'bigint') return Number(valeur);
  if (Array.isArray(valeur)) return valeur.map(serialiser);
  if (valeur instanceof Date) return valeur.toISOString();
  if (valeur && typeof valeur === 'object' && typeof valeur.toNumber === 'function') {
    return valeur.toNumber();
  }
  if (valeur && typeof valeur === 'object') {
    return Object.fromEntries(Object.entries(valeur).map(([c, v]) => [c, serialiser(v)]));
  }
  return valeur;
}

/** Capture les rejets d'un handler async pour éviter les crashs silencieux. */
export function asyncHandler(handler) {
  return (req, res, next) => Promise.resolve(handler(req, res, next)).catch(next);
}

/** Gestionnaire d'erreurs à monter en dernier sur l'application Express. */
export function gestionnaireErreurs(err, _req, res, _suite) {
  console.error('unhandled error:', err);
  if (res.headersSent) return;
  error(res, 500, 'Une erreur est survenue. Réessayez ou contactez le support.', 'ERREUR_INTERNE');
}
