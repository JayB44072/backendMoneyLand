/**
 * API Gateway — point d'entrée unique de MyMOFI.
 *
 * Les applications mobile et desktop ne connaissent que cette adresse. La
 * Gateway achemine chaque requête vers le microservice compétent, applique une
 * limitation de débit sur les routes sensibles, et masque la topologie interne
 * du réseau.
 *
 * Elle ne rejoue PAS les contrôles métier : chaque service revérifie le jeton
 * et les droits. La Gateway est un aiguillage, pas un gardien.
 */

import express from 'express';

const app = express();

// ─── Cartographie des services ──────────────────────────────────────────────

const SERVICES = {
  auth:         process.env.URL_AUTH         || 'http://localhost:8081',
  comptes:      process.env.URL_COMPTES      || 'http://localhost:8082',
  transactions: process.env.URL_TRANSACTIONS || 'http://localhost:8083',
  credits:      process.env.URL_CREDITS      || 'http://localhost:8084',
  sync:         process.env.URL_SYNC         || 'http://localhost:8085',
  cotisations:  process.env.URL_COTISATIONS  || 'http://localhost:8086',
  assurances:   process.env.URL_ASSURANCES   || 'http://localhost:8087',
  config:       process.env.URL_CONFIG       || 'http://localhost:8088',
  ia:           process.env.URL_IA           || 'http://localhost:8089',
};

/**
 * Préfixe d'URL → service. L'ordre compte : le premier préfixe qui correspond
 * gagne, donc les chemins les plus spécifiques viennent en premier.
 */
const ROUTAGE = [
  ['/auth',         'auth'],
  ['/comptes',      'comptes'],
  ['/clients',      'comptes'],
  ['/transactions', 'transactions'],
  ['/credits',      'credits'],
  ['/cotisations',  'cotisations'],
  ['/assurances',   'assurances'],
  ['/preferences',  'config'],
  ['/config',       'config'],
  ['/notifications', 'config'],
  ['/sync',         'sync'],
  ['/ia',           'ia'],
];

/**
 * Routes internes, réservées aux appels de service à service. Elles ne doivent
 * jamais être joignables depuis une application : elles court-circuitent les
 * contrôles d'agence.
 */
const PREFIXES_INTERDITS = ['/interne', '/notifications/interne'];

function serviceCible(chemin) {
  for (const [prefixe, service] of ROUTAGE) {
    if (chemin === prefixe || chemin.startsWith(prefixe + '/') || chemin.startsWith(prefixe + '?')) {
      return service;
    }
  }
  return null;
}

// ─── Limitation de débit ────────────────────────────────────────────────────

/**
 * Limiteur en mémoire. Suffisant pour un serveur tour d'agence : un seul
 * processus Gateway par site. À remplacer par Redis le jour où la Gateway
 * tournera en plusieurs instances.
 */
const compteurs = new Map();

function limiter({ fenetreMs, maximum }) {
  return (req, res, suite) => {
    const cle = `${req.ip}:${req.path}`;
    const maintenant = Date.now();

    const entree = compteurs.get(cle);
    if (!entree || maintenant > entree.expire) {
      compteurs.set(cle, { compte: 1, expire: maintenant + fenetreMs });
      return suite();
    }

    entree.compte++;
    if (entree.compte > maximum) {
      const secondes = Math.ceil((entree.expire - maintenant) / 1000);
      return res.status(429).json({
        message: `Trop de tentatives. Réessayez dans ${secondes} seconde${secondes > 1 ? 's' : ''}.`,
        code: 'TROP_DE_REQUETES',
      });
    }
    suite();
  };
}

// Purge périodique pour que la table ne grossisse pas indéfiniment.
setInterval(() => {
  const maintenant = Date.now();
  for (const [cle, entree] of compteurs) {
    if (maintenant > entree.expire) compteurs.delete(cle);
  }
}, 60_000).unref();

// ─── Middlewares ────────────────────────────────────────────────────────────

app.disable('x-powered-by');
app.use(express.json({ limit: '5mb' }));

// Les applications tournent en local (Electron) ou en natif (mobile) : seule
// une origine explicitement configurée est acceptée.
app.use((req, res, suite) => {
  const origine = process.env.ORIGINE_AUTORISEE;
  if (origine) {
    res.setHeader('Access-Control-Allow-Origin', origine);
    res.setHeader('Access-Control-Allow-Headers', 'Content-Type, Authorization, X-Agence-Code');
    res.setHeader('Access-Control-Allow-Methods', 'GET, POST, PUT, PATCH, DELETE, OPTIONS');
  }
  if (req.method === 'OPTIONS') return res.sendStatus(204);
  suite();
});

// La connexion est la porte d'entrée : c'est elle qu'on protège en premier
// contre le bourrage de mots de passe.
app.use('/auth/connexion-personnel', limiter({ fenetreMs: 60_000, maximum: 10 }));
app.use('/auth/connexion-client', limiter({ fenetreMs: 60_000, maximum: 10 }));
app.use('/auth/inscription-client', limiter({ fenetreMs: 60_000, maximum: 5 }));

// ─── Santé ──────────────────────────────────────────────────────────────────

app.get('/sante', (_req, res) => {
  res.json({ service: 'gateway', statut: 'ok', services: Object.keys(SERVICES) });
});

/** Interroge chaque service pour donner à la DG une vue d'ensemble. */
app.get('/sante/services', async (_req, res) => {
  const resultats = await Promise.all(
    Object.entries(SERVICES).map(async ([nom, base]) => {
      try {
        const controleur = new AbortController();
        const minuteur = setTimeout(() => controleur.abort(), 3000);
        const reponse = await fetch(`${base}/sante`, { signal: controleur.signal });
        clearTimeout(minuteur);
        return { service: nom, statut: reponse.ok ? 'ok' : 'degrade', url: base };
      } catch {
        return { service: nom, statut: 'injoignable', url: base };
      }
    }),
  );
  res.json(resultats);
});

// ─── Acheminement ───────────────────────────────────────────────────────────

app.use(async (req, res) => {
  if (PREFIXES_INTERDITS.some(p => req.path.startsWith(p))) {
    return res.status(404).json({ message: 'Ressource introuvable', code: 'INTROUVABLE' });
  }

  const service = serviceCible(req.path);
  if (!service) {
    return res.status(404).json({ message: 'Ressource introuvable', code: 'INTROUVABLE' });
  }

  const cible = SERVICES[service] + req.originalUrl;

  // Les en-têtes de saut (hop-by-hop) et ceux gérés par fetch ne se relaient pas.
  const entetes = { ...req.headers };
  delete entetes.host;
  delete entetes['content-length'];
  delete entetes.connection;

  const controleur = new AbortController();
  const minuteur = setTimeout(() => controleur.abort(), 30_000);

  try {
    const reponse = await fetch(cible, {
      method: req.method,
      headers: entetes,
      body: ['GET', 'HEAD'].includes(req.method) ? undefined : JSON.stringify(req.body),
      signal: controleur.signal,
    });

    const texte = await reponse.text();
    res.status(reponse.status);

    const typeContenu = reponse.headers.get('content-type');
    if (typeContenu) res.setHeader('Content-Type', typeContenu);

    res.send(texte);
  } catch (e) {
    if (e.name === 'AbortError') {
      console.error(`gateway: timeout on ${service} (${cible})`);
      return res.status(504).json({
        message: 'Le serveur met trop de temps à répondre. Réessayez.',
        code: 'TIMEOUT',
      });
    }

    console.error(`gateway: ${service} unreachable (${cible}):`, e.message);
    res.status(503).json({
      message: 'Service temporairement indisponible. Vos données locales sont conservées.',
      code: 'SERVICE_INDISPONIBLE',
    });
  } finally {
    clearTimeout(minuteur);
  }
});

const port = process.env.PORT || 8080;
app.listen(port, () => {
  console.log(`gateway listening on :${port}`);
  for (const [nom, url] of Object.entries(SERVICES)) {
    console.log(`  ${nom.padEnd(13)} -> ${url}`);
  }
});
