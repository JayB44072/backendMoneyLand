/**
 * Service Cotisations — épargnes, collectes journalières (aladji),
 * parts sociales, fonds de solidarité et tontines.
 */

import express from 'express';
import { PrismaClient } from '@prisma/client';

import { gestionnaireErreurs } from '../../../shared/middleware.js';
import { routesEpargnes } from './epargnes.js';
import { routesCollectes } from './collectes.js';
import { routesParts } from './parts.js';
import { routesFonds } from './fonds.js';
import { routesTontines } from './tontines.js';
import { demarrerBalayageTontines } from './tontines-echeances.js';

const prisma = new PrismaClient();
const app = express();

app.use(express.json({ limit: '1mb' }));

app.get('/sante', (_req, res) => {
  res.json({ service: 'cotisations', statut: 'ok' });
});

app.use('/cotisations/epargnes', routesEpargnes(prisma));
app.use('/cotisations', routesCollectes(prisma));
app.use('/cotisations/parts', routesParts(prisma));
app.use('/cotisations/fonds', routesFonds(prisma));
app.use('/cotisations/tontines', routesTontines(prisma));

app.use(gestionnaireErreurs);

const port = process.env.PORT || 8086;
// Les échéances des tontines ne dépendent d'aucun geste humain : démarrage
// après le délai d'invitation, versement de la cagnotte et pénalités à la fin
// de chaque tour. Sans ce balayage, une tontine resterait figée au premier tour.
demarrerBalayageTontines(prisma);

const serveur = app.listen(port, () => {
  console.log(`cotisations service listening on :${port}`);
});

// Arrêt propre : on laisse les requêtes en cours se terminer avant de fermer
// la connexion à la base.
for (const signal of ['SIGTERM', 'SIGINT']) {
  process.on(signal, () => {
    serveur.close(async () => {
      await prisma.$disconnect();
      process.exit(0);
    });
  });
}
