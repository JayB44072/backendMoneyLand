"""Schémas d'entrée et de sortie pour le scoring et la détection de fraude."""

from __future__ import annotations

from pydantic import BaseModel, Field


class RequestScoreCredit(BaseModel):
    client_id: str
    demande_id: str | None = None
    montant_demande: int = Field(gt=0, description="Montant en FCFA entiers")
    duree_mois: int = Field(gt=0, le=120)


class ReponseScoreCredit(BaseModel):
    score: float
    niveau_risque: str
    facteurs: dict
    recommandation: str


class RequestAnalyseTransaction(BaseModel):
    transaction_id: str
    utilisateur_id: str
    compte_id: str
    montant: int = Field(gt=0, description="Montant en FCFA entiers")
    type_operation: str
    agence_code: str
    heure: int = Field(ge=0, le=23)


class ReponseAnalyseTransaction(BaseModel):
    suspecte: bool
    score_risque: float
    motifs: list[str]
    message: str


class AlerteFraudeSortie(BaseModel):
    id: str
    transaction_id: str | None
    type_alerte: str
    score_risque: float
    details: dict
    agence_code: str
    created_at: str
