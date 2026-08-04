"""Modèles liés à la vérification d'identité et des pièces justificatives."""

from __future__ import annotations

import uuid
from datetime import datetime

from sqlalchemy import Boolean, DateTime, Integer, Numeric, String, Text, func
from sqlalchemy.dialects.postgresql import JSONB
from sqlalchemy.orm import Mapped, mapped_column

from .base import SCHEMA, Base, uuid_pk, uuid_ref


class VerificationIdentite(Base):
    """Comparaison du visage de la CNI avec celui du selfie.

    Réalisée à l'ouverture de compte. Le seuil appliqué est figé dans la ligne :
    s'il évolue plus tard, on sait toujours sur quelle base la décision a été
    prise.
    """

    __tablename__ = "verifications_identite"
    __table_args__ = {"schema": SCHEMA}

    id: Mapped[uuid.UUID] = uuid_pk()
    client_id: Mapped[uuid.UUID] = uuid_ref(index=True)

    photo_cni_chemin: Mapped[str] = mapped_column(String(500), nullable=False)
    photo_selfie_chemin: Mapped[str] = mapped_column(String(500), nullable=False)

    score_similarite: Mapped[float | None] = mapped_column(Numeric(5, 4))
    seuil_applique: Mapped[float] = mapped_column(Numeric(5, 4), nullable=False)
    resultat: Mapped[bool | None] = mapped_column(Boolean)

    erreur: Mapped[str | None] = mapped_column(Text)
    duree_ms: Mapped[int | None] = mapped_column(Integer)

    created_at: Mapped[datetime] = mapped_column(DateTime, server_default=func.now())


class ExtractionOcr(Base):
    """Lecture automatique d'une pièce justificative.

    Le résultat n'alimente jamais la fiche client sans contrôle : un agent
    valide les données extraites d'abord.
    """

    __tablename__ = "extractions_ocr"
    __table_args__ = {"schema": SCHEMA}

    id: Mapped[uuid.UUID] = uuid_pk()
    client_id: Mapped[uuid.UUID] = uuid_ref(index=True)
    document_id: Mapped[uuid.UUID] = uuid_ref()

    type_document: Mapped[str] = mapped_column(String(60), nullable=False)
    donnees_extraites: Mapped[dict | None] = mapped_column(JSONB)
    score_confiance: Mapped[float | None] = mapped_column(Numeric(5, 4))
    valide_manuellement: Mapped[bool] = mapped_column(Boolean, default=False)

    created_at: Mapped[datetime] = mapped_column(DateTime, server_default=func.now())


class DetectionFauxDocument(Base):
    """Analyse d'authenticité d'une pièce justificative.

    Un document signalé « suspect » n'est pas rejeté automatiquement : c'est un
    signal pour que l'agent regarde de plus près.
    """

    __tablename__ = "detections_faux_documents"
    __table_args__ = {"schema": SCHEMA}

    id: Mapped[uuid.UUID] = uuid_pk()
    document_id: Mapped[uuid.UUID] = uuid_ref(index=True)

    score_authenticite: Mapped[float] = mapped_column(Numeric(5, 4), nullable=False)
    indicateurs: Mapped[dict] = mapped_column(JSONB, nullable=False)
    resultat: Mapped[str] = mapped_column(String(20), nullable=False)

    created_at: Mapped[datetime] = mapped_column(DateTime, server_default=func.now())
