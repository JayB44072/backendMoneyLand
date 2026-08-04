"""Modèles SQLAlchemy du service IA — schéma ``ia``.

Toutes les tables sont créées par ``database.creer_tables()`` au démarrage.
Les scores et niveaux de confiance sont des ``Numeric`` : ce ne sont pas des
montants. Les rares montants manipulés ici restent en ``BigInteger``, FCFA
entiers.
"""

from .base import SCHEMA, Base
from .identite import DetectionFauxDocument, ExtractionOcr, VerificationIdentite
from .pilotage import PrevisionTresorerie, RapportIa, RecommandationProduit
from .scoring import AlerteFraude, EstimationGarantie, ScoreCreditIa

__all__ = [
    "SCHEMA",
    "Base",
    # identité
    "VerificationIdentite",
    "ExtractionOcr",
    "DetectionFauxDocument",
    # scoring
    "ScoreCreditIa",
    "AlerteFraude",
    "EstimationGarantie",
    # pilotage
    "PrevisionTresorerie",
    "RecommandationProduit",
    "RapportIa",
]
