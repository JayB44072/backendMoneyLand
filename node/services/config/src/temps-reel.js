/**
 * Canal temps réel des notifications.
 *
 * Sans lui, mobile et desktop devaient interroger le serveur en boucle : une
 * notification pouvait mettre trente secondes à apparaître, et le compteur de
 * non-lues restait faux jusqu'au prochain sondage. Ici le serveur pousse dès
 * l'écriture en base.
 *
 * Le WebSocket ne fait que *prévenir*. Il ne remplace pas l'API REST : une
 * agence hors ligne ou un poste qui vient de se reconnecter recharge toujours
 * sa liste par HTTP. Un message perdu n'est donc jamais une notification
 * perdue.
 */

import { WebSocketServer } from 'ws';
import jwt from 'jsonwebtoken';

/** Sockets ouverts, indexés par utilisateur : un agent peut avoir plusieurs postes. */
const connexions = new Map();

/** Un poste silencieux plus longtemps que ce délai est considéré mort. */
const INTERVALLE_PING = 30_000;

function secretJwt() {
  return process.env.MYMOFI_JWT_SECRET
    || 'secret-de-developpement-a-ne-jamais-utiliser-en-production';
}

/**
 * Le jeton passe en paramètre d'URL et non en en-tête : l'API WebSocket des
 * navigateurs et de React Native ne permet pas d'ajouter d'en-tête à la
 * poignée de main. La connexion est locale au réseau de l'agence et le jeton
 * reste court ; en production, exiger wss:// pour qu'il ne circule pas en clair.
 */
function utilisateurDuJeton(url) {
  try {
    const jeton = new URL(url, 'http://local').searchParams.get('jeton');
    if (!jeton) return null;
    const claims = jwt.verify(jeton, secretJwt());
    return claims.uid ?? claims.sub ?? null;
  } catch {
    return null;
  }
}

export function installerTempsReel(serveur) {
  // noServer : on veut refuser la poignée de main d'un jeton invalide plutôt
  // que d'accepter la connexion puis de la fermer.
  const wss = new WebSocketServer({ noServer: true });

  serveur.on('upgrade', (requete, socket, tete) => {
    if (!requete.url?.startsWith('/temps-reel')) {
      socket.destroy();
      return;
    }

    const utilisateurId = utilisateurDuJeton(requete.url);
    if (!utilisateurId) {
      socket.write('HTTP/1.1 401 Unauthorized\r\n\r\n');
      socket.destroy();
      return;
    }

    wss.handleUpgrade(requete, socket, tete, (ws) => {
      ws.utilisateurId = utilisateurId;
      ws.vivant = true;
      wss.emit('connection', ws);
    });
  });

  wss.on('connection', (ws) => {
    const id = ws.utilisateurId;
    if (!connexions.has(id)) connexions.set(id, new Set());
    connexions.get(id).add(ws);

    ws.on('pong', () => { ws.vivant = true; });

    ws.on('close', () => {
      const sockets = connexions.get(id);
      if (!sockets) return;
      sockets.delete(ws);
      if (sockets.size === 0) connexions.delete(id);
    });

    // Le client sait ainsi qu'il peut cesser de sonder.
    ws.send(JSON.stringify({ type: 'pret' }));
  });

  // Un poste éteint brutalement laisse un socket ouvert côté serveur : sans ce
  // battement, la table de connexions enflerait indéfiniment.
  const battement = setInterval(() => {
    for (const ws of wss.clients) {
      if (!ws.vivant) { ws.terminate(); continue; }
      ws.vivant = false;
      ws.ping();
    }
  }, INTERVALLE_PING);

  wss.on('close', () => clearInterval(battement));

  console.log('config: realtime channel ready on /temps-reel');
  return wss;
}

/**
 * Pousse un événement vers tous les postes d'un utilisateur.
 * Silencieux s'il n'est pas connecté : la notification reste en base.
 */
export function pousserVers(utilisateurId, evenement) {
  const sockets = connexions.get(utilisateurId);
  if (!sockets || sockets.size === 0) return 0;

  const charge = JSON.stringify(evenement);
  let envoyes = 0;
  for (const ws of sockets) {
    // 1 === OPEN. Un socket en cours de fermeture ferait lever send().
    if (ws.readyState === 1) {
      ws.send(charge);
      envoyes++;
    }
  }
  return envoyes;
}

/** Utile au diagnostic : combien de postes sont à l'écoute. */
export function postesConnectes() {
  let total = 0;
  for (const sockets of connexions.values()) total += sockets.size;
  return { utilisateurs: connexions.size, sockets: total };
}
