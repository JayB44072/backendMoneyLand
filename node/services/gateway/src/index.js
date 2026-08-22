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
import http from 'http';
import https from 'https';
import { URL } from 'url';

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
  // Caisses des caissières et coffres d'agence : servis par le même
  // service que les transactions, puisque ce sont les mêmes espèces.
  ['/caisses',      'transactions'],
  ['/tresorerie',   'transactions'],
  ['/credits',      'credits'],
  ['/cotisations',  'cotisations'],
  ['/assurances',   'assurances'],
  ['/preferences',  'config'],
  ['/config',       'config'],
  ['/notifications', 'config'],
  ['/rapports',     'comptes'],
  ['/sync',         'sync'],
];

/**
 * Routes internes, réservées aux appels de service à service. Elles ne doivent
 * jamais être joignables depuis une application : elles court-circuitent les
 * contrôles d'agence.
 *
 * `/ia` en fait partie : le service IA est appelé par les autres services, pas
 * par les applications. Il est absent de ROUTAGE, et listé ici pour que la
 * règle reste explicite si quelqu'un l'y rajoute un jour.
 */
const PREFIXES_INTERDITS = ['/interne', '/notifications/interne', '/ia'];

function serviceCible(path) {
  for (const [prefixe, service] of ROUTAGE) {
    if (path === prefixe || path.startsWith(prefixe + '/') || path.startsWith(prefixe + '?')) {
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
const counters = new Map();

function limiter({ fenetreMs, maximum }) {
  return (req, res, next) => {
    const cle = `${req.ip}:${req.path}`;
    const maintenant = Date.now();

    const entry = counters.get(cle);
    if (!entry || maintenant > entry.expire) {
      counters.set(cle, { compte: 1, expire: maintenant + fenetreMs });
      return next();
    }

    entry.compte++;
    if (entry.compte > maximum) {
      const secondes = Math.ceil((entry.expire - maintenant) / 1000);
      return res.status(429).json({
        message: `Trop de tentatives. Réessayez dans ${secondes} seconde${secondes > 1 ? 's' : ''}.`,
        code: 'TROP_DE_REQUETES',
      });
    }
    next();
  };
}

// Purge périodique pour que la table ne grossisse pas indéfiniment.
setInterval(() => {
  const maintenant = Date.now();
  for (const [cle, entry] of counters) {
    if (maintenant > entry.expire) counters.delete(cle);
  }
}, 60_000).unref();

// ─── Middlewares ────────────────────────────────────────────────────────────

app.disable('x-powered-by');
app.use(express.json({ limit: '5mb' }));

// Les applications tournent en local (Electron) ou en natif (mobile) : seule
// une origine explicitement configurée est acceptée.
app.use((req, res, next) => {
  const origine = process.env.ORIGINE_AUTORISEE;
  if (origine) {
    res.setHeader('Access-Control-Allow-Origin', origine);
    res.setHeader('Access-Control-Allow-Headers', 'Content-Type, Authorization, X-Agence-Code');
    res.setHeader('Access-Control-Allow-Methods', 'GET, POST, PUT, PATCH, DELETE, OPTIONS');
  }
  if (req.method === 'OPTIONS') return res.sendStatus(204);
  next();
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
        const controller = new AbortController();
        const timer = setTimeout(() => controller.abort(), 3000);
        const response = await fetch(`${base}/sante`, { signal: controller.signal });
        clearTimeout(timer);
        return { service: nom, statut: response.ok ? 'ok' : 'degrade', url: base };
      } catch {
        return { service: nom, statut: 'injoignable', url: base };
      }
    }),
  );
  res.json(resultats);
});

// ─── Proxy HTTP natif ────────────────────────────────────────────────────────

function proxy(cible, req, res) {
  return new Promise((resolve) => {
    const u = new URL(cible);
    const sansCors = ['GET', 'HEAD'].includes(req.method);
    const estMultipart = (req.headers['content-type'] || '').startsWith('multipart/');

    // Les requêtes multipart (téléversement de fichiers) sont pipées brutes :
    // express.json() ne les consomme pas et le backend a besoin du boundary.
    // Les requêtes JSON passent par le chemin habituel (parse + re-sérialise).
    const corps = (sansCors || estMultipart) ? null : JSON.stringify(req.body);

    const entetes = {
      ...(req.headers.authorization ? { authorization: req.headers.authorization } : {}),
      ...(req.headers['x-agence-code'] ? { 'x-agence-code': req.headers['x-agence-code'] } : {}),
      ...(req.headers['idempotency-key'] ? { 'idempotency-key': req.headers['idempotency-key'] } : {}),
    };
    if (estMultipart) {
      // Transmettre le Content-Type avec son boundary tel quel.
      entetes['content-type'] = req.headers['content-type'];
      if (req.headers['content-length']) entetes['content-length'] = req.headers['content-length'];
    } else if (!sansCors) {
      entetes['content-type'] = 'application/json';
      if (corps) entetes['content-length'] = String(Buffer.byteLength(corps));
    }

    const opts = {
      hostname: u.hostname,
      port: u.port || (u.protocol === 'https:' ? 443 : 80),
      path: u.pathname + (u.search || ''),
      method: req.method,
      headers: entetes,
    };

    const lib = u.protocol === 'https:' ? https : http;
    const preq = lib.request(opts, (presp) => {
      res.status(presp.statusCode);
      const ct = presp.headers['content-type'];
      if (ct) res.setHeader('Content-Type', ct);
      const chunks = [];
      presp.on('data', c => chunks.push(c));
      presp.on('end', () => { res.send(Buffer.concat(chunks)); resolve(); });
    });
    preq.on('error', (e) => {
      console.error(`gateway proxy error (${cible}):`, e.message);
      res.status(503).json({ message: 'Service temporairement indisponible.', code: 'SERVICE_INDISPONIBLE' });
      resolve();
    });
    preq.setTimeout(60_000, () => {
      preq.destroy();
      res.status(504).json({ message: 'Le serveur met trop de temps à répondre. Réessayez.', code: 'TIMEOUT' });
      resolve();
    });

    if (estMultipart) {
      req.pipe(preq);
    } else {
      if (corps) preq.write(corps);
      preq.end();
    }
  });
}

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
  await proxy(cible, req, res);
});

const port = process.env.PORT || 8080;
app.listen(port, () => {
  console.log(`gateway listening on :${port}`);
  for (const [nom, url] of Object.entries(SERVICES)) {
    console.log(`  ${nom.padEnd(13)} -> ${url}`);
  }
});
