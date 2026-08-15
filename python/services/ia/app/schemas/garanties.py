"""Schémas d'entrée et de sortie pour l'estimation des garanties."""

from __future__ import annotations

from pydantic import BaseModel, Field


class RequestEstimation(BaseModel):
    garantie_id: str
    type_garantie: str
    description: str | None = None

    # Éléments quantitatifs, fournis quand l'agent en dispose. Plus il y en a,
    # plus l'estimation est resserrée.
    annee: int | None = Field(default=None, ge=1950, le=2100)
    superficie_m2: float | None = Field(default=None, gt=0)
    etat: str | None = Field(default=None, description="neuf, bon, moyen ou mauvais")


class ReponseEstimation(BaseModel):
    valeur_estimee: int
    fourchette_basse: int
    fourchette_haute: int
    score_confiance: float
    methode: str
    message: str
