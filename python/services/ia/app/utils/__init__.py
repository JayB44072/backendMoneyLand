"""Utilitaires transverses du service IA."""

from .formatage import accord, fcfa, niveau_risque, pourcentage
from .modeles_ia import exiger, modeles_disponibles

__all__ = [
    "fcfa",
    "pourcentage",
    "niveau_risque",
    "accord",
    "modeles_disponibles",
    "exiger",
]
