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
export function authentifier(req, res, suite) {
  const entete = req.headers.authorization;
  if (!entete?.startsWith('Bearer ')) {
    return erreur(res, 401, 'Authentification requise', 'NON_AUTHENTIFIE');
  }

  try {
    const claims = jwt.verify(entete.slice(7), secret(), { algorithms: ['HS256'] });
    req.utilisateur = {
      id: claims.uid,
      role: claims.role,
      agenceCode: claims.agence,
    };
    suite();
  } catch {
    return erreur(res, 401, 'Session expirée, veuillez vous reconnecter', 'SESSION_EXPIREE');
  }
}

/** N'autorise que les rôles listés. À poser après `authentifier`. */
export function exigerRole(...roles) {
  return (req, res, suite) => {
    if (!req.utilisateur || !roles.includes(req.utilisateur.role)) {
      return erreur(res, 403, 'Action non autorisée pour votre rôle', 'NON_AUTORISE');
    }
    suite();
  };
}

/**
 * Valide le corps de la requête avec un schéma Zod. Le premier message
 * d'erreur est renvoyé tel quel : il est rédigé pour l'utilisateur final.
 */
export function valider(schema) {
  return (req, res, suite) => {
    const analyse = schema.safeParse(req.body);
    if (!analyse.success) {
      const premier = analyse.error.issues[0];
      const chemin = premier.path.join('.');
      return erreur(
        res,
        400,
        chemin ? `${chemin} : ${premier.message}` : premier.message,
        'DONNEES_INVALIDES',
      );
    }
    req.donnees = analyse.data;
    suite();
  };
}

/** Idem pour les paramètres de requête (query string). */
export function validerQuery(schema) {
  return (req, res, suite) => {
    const analyse = schema.safeParse(req.query);
    if (!analyse.success) {
      const premier = analyse.error.issues[0];
      return erreur(res, 400, premier.message, 'DONNEES_INVALIDES');
    }
    req.filtres = analyse.data;
    suite();
  };
}

// ─── Réponses ────────────────────────────────────────────────────────────────

export function erreur(res, statut, message, code) {
  return res.status(statut).json({ message, code });
}

export function ok(res, donnees) {
  return res.json(serialiser(donnees));
}

export function cree(res, donnees) {
  return res.status(201).json(serialiser(donnees));
}

/**
 * Journalise le détail technique et ne renvoie qu'un message neutre :
 * l'utilisateur n'a pas à connaître la structure de la base.
 */
export function interne(res, err, contexte) {
  console.error(`error [${contexte}]:`, err);
  return erreur(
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
 */
export function serialiser(valeur) {
  if (typeof valeur === 'bigint') return Number(valeur);
  if (Array.isArray(valeur)) return valeur.map(serialiser);
  if (valeur instanceof Date) return valeur.toISOString();
  if (valeur && typeof valeur === 'object') {
    return Object.fromEntries(Object.entries(valeur).map(([c, v]) => [c, serialiser(v)]));
  }
  return valeur;
}

/** Capture les rejets d'un handler async pour éviter les crashs silencieux. */
export function asyncHandler(handler) {
  return (req, res, suite) => Promise.resolve(handler(req, res, suite)).catch(suite);
}

/** Gestionnaire d'erreurs à monter en dernier sur l'application Express. */
export function gestionnaireErreurs(err, _req, res, _suite) {
  console.error('unhandled error:', err);
  if (res.headersSent) return;
  erreur(res, 500, 'Une erreur est survenue. Réessayez ou contactez le support.', 'ERREUR_INTERNE');
}
