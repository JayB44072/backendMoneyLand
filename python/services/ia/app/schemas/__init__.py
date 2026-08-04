"""Schémas Pydantic — contrats d'entrée et de sortie de l'API IA.

Séparés des modèles SQLAlchemy : ce qui circule sur le réseau n'a pas à
refléter la structure des tables.
"""

from .garanties import RequeteEstimation, ReponseEstimation
from .identite import (
    ReponseAuthenticite, ReponseComparaisonVisages, ReponseOcr,
    RequeteAuthenticite, RequeteComparaisonVisages, RequeteOcr,
)
from .pilotage import RecommandationSortie, ReponsePrevision, ReponseRapport
from .scoring import (
    AlerteFraudeSortie, ReponseAnalyseTransaction, ReponseScoreCredit,
    RequeteAnalyseTransaction, RequeteScoreCredit,
)

__all__ = [
    # identité
    "RequeteComparaisonVisages",
    "ReponseComparaisonVisages",
    "RequeteOcr",
    "ReponseOcr",
    "RequeteAuthenticite",
    "ReponseAuthenticite",
    # scoring
    "RequeteScoreCredit",
    "ReponseScoreCredit",
    "RequeteAnalyseTransaction",
    "ReponseAnalyseTransaction",
    "AlerteFraudeSortie",
    # garanties
    "RequeteEstimation",
    "ReponseEstimation",
    # pilotage
    "ReponsePrevision",
    "RecommandationSortie",
    "ReponseRapport",
]
