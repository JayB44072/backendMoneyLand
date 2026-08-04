"""Schémas d'entrée et de sortie pour le pilotage."""

from __future__ import annotations

from pydantic import BaseModel


class ReponsePrevision(BaseModel):
    agence_code: str
    besoin_estime: int
    fourchette_basse: int
    fourchette_haute: int
    niveau_confiance: float
    message: str


class RecommandationSortie(BaseModel):
    type_produit: str
    message: str


class ReponseRapport(BaseModel):
    date: str
    contenu: str
    donnees: dict
