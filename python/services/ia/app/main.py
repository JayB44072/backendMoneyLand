"""Service IA de MyMOFI — MoneyLand Finances.

Fonctions couvertes :
  · comparaison du visage de la CNI avec le selfie, à l'ouverture de compte
  · lecture automatique des pièces justificatives (OCR)
  · détection de documents falsifiés
  · score de risque avant passage en comité de crédit
  · détection de transactions inhabituelles
  · estimation de la valeur des garanties
  · prévision de trésorerie par agence
  · recommandations de produits
  · rapport journalier rédigé pour la Direction Générale

Le service est appelé par les autres microservices, jamais directement par les
applications : la Gateway ne relaie pas ses routes.
"""

from __future__ import annotations

import logging
from contextlib import asynccontextmanager

from fastapi import FastAPI, Request
from fastapi.responses import JSONResponse

from .config import reglages
from .database import creer_tables
from .routeurs import garanties, identite, pilotage, scoring
from .utils import modeles_disponibles

logging.basicConfig(
    level=logging.INFO,
    format="%(asctime)s %(levelname)s %(name)s %(message)s",
)
logger = logging.getLogger("ia")


@asynccontextmanager
async def cycle_de_vie(_app: FastAPI):
    """Prépare le schéma et signale les capacités manquantes au démarrage."""
    creer_tables()
    logger.info("ia: schema tables ensured")

    for fonction, present in modeles_disponibles().items():
        if not present:
            logger.warning("ia: %s unavailable — related endpoints return 503", fonction)

    yield


app = FastAPI(
    title=f"{reglages.app_nom} — Service IA",
    description=f"Intelligence artificielle de {reglages.institution_nom}",
    version="1.0.0",
    lifespan=cycle_de_vie,
    # La documentation interactive n'a pas à être exposée en production.
    docs_url=None if reglages.en_production else "/docs",
    redoc_url=None,
)

app.include_router(identite.routeur)
app.include_router(scoring.routeur)
app.include_router(garanties.routeur)
app.include_router(pilotage.routeur)


@app.get("/sante", tags=["santé"])
def sante() -> dict:
    """État du service et des bibliothèques d'analyse installées."""
    return {
        "service": "ia",
        "statut": "ok",
        "modeles": modeles_disponibles(),
    }


@app.exception_handler(Exception)
async def erreur_inattendue(_requete: Request, exception: Exception) -> JSONResponse:
    """Journalise le détail technique et ne renvoie qu'un message neutre.

    L'utilisateur final n'a pas à connaître la structure interne du service.
    """
    logger.exception("unhandled error: %s", exception)
    return JSONResponse(
        status_code=500,
        content={
            "message": "Une erreur est survenue. Réessayez ou contactez le support.",
            "code": "ERREUR_INTERNE",
        },
    )
