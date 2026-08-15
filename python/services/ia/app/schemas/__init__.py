"""Schémas Pydantic — contrats d'entrée et de sortie de l'API IA.

Séparés des modèles SQLAlchemy : ce qui circule sur le réseau n'a pas à
refléter la structure des tables.
"""

from .garanties import RequestEstimation, ReponseEstimation
from .identite import (
    ReponseAuthenticite, ReponseComparaisonVisages, ReponseOcr, ReponseVivacite,
    RequestAuthenticite, RequestComparaisonVisages, RequestOcr, RequestVivacite,
)
from .pilotage import RecommandationSortie, ReponsePrevision, ReponseRapport
from .scoring import (
    AlerteFraudeSortie, ReponseAnalyseTransaction, ReponseScoreCredit,
    RequestAnalyseTransaction, RequestScoreCredit,
)

__all__ = [
    # identité
    "RequestComparaisonVisages",
    "ReponseComparaisonVisages",
    "RequestOcr",
    "ReponseOcr",
    "RequestAuthenticite",
    "ReponseAuthenticite",
    "RequestVivacite",
    "ReponseVivacite",
    # scoring
    "RequestScoreCredit",
    "ReponseScoreCredit",
    "RequestAnalyseTransaction",
    "ReponseAnalyseTransaction",
    "AlerteFraudeSortie",
    # garanties
    "RequestEstimation",
    "ReponseEstimation",
    # pilotage
    "ReponsePrevision",
    "RecommandationSortie",
    "ReponseRapport",
]
