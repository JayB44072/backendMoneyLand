"""Schémas d'entrée et de sortie pour la vérification d'identité."""

from __future__ import annotations

from pydantic import BaseModel, Field


class RequeteComparaisonVisages(BaseModel):
    client_id: str
    photo_cni_chemin: str
    photo_selfie_chemin: str
    # Permet de durcir ponctuellement le seuil sur un dossier sensible.
    seuil: float | None = Field(default=None, ge=0.0, le=1.0)


class ReponseComparaisonVisages(BaseModel):
    correspondance: bool
    score: float
    seuil_applique: float
    message: str


class RequeteOcr(BaseModel):
    client_id: str
    document_id: str
    type_document: str
    chemin_fichier: str


class ReponseOcr(BaseModel):
    donnees: dict
    score_confiance: float
    controle_manuel_requis: bool
    message: str


class RequeteAuthenticite(BaseModel):
    document_id: str
    chemin_fichier: str


class ReponseAuthenticite(BaseModel):
    resultat: str
    score_authenticite: float
    indicateurs: dict
    message: str
