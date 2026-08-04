"""Modèles liés au pilotage : trésorerie, recommandations, rapports."""

from __future__ import annotations

import uuid
from datetime import datetime

from sqlalchemy import BigInteger, Boolean, DateTime, Numeric, String, Text, func
from sqlalchemy.dialects.postgresql import JSONB
from sqlalchemy.orm import Mapped, mapped_column

from .base import SCHEMA, Base, uuid_pk, uuid_ref


class PrevisionTresorerie(Base):
    """Besoin de liquidité prévu pour une agence à une date donnée."""

    __tablename__ = "previsions_tresorerie"
    __table_args__ = {"schema": SCHEMA}

    id: Mapped[uuid.UUID] = uuid_pk()
    agence_code: Mapped[str] = mapped_column(String(20), nullable=False, index=True)
    date_prevision: Mapped[datetime] = mapped_column(DateTime, nullable=False, index=True)

    montant_prevu: Mapped[int] = mapped_column(BigInteger, nullable=False)
    type: Mapped[str] = mapped_column(String(30), nullable=False)
    niveau_confiance: Mapped[float] = mapped_column(Numeric(5, 4), nullable=False)

    created_at: Mapped[datetime] = mapped_column(DateTime, server_default=func.now())


class RecommandationProduit(Base):
    """Produit suggéré à un client d'après son historique."""

    __tablename__ = "recommandations_produits"
    __table_args__ = {"schema": SCHEMA}

    id: Mapped[uuid.UUID] = uuid_pk()
    client_id: Mapped[uuid.UUID] = uuid_ref(index=True)

    type_produit: Mapped[str] = mapped_column(String(30), nullable=False)
    message: Mapped[str] = mapped_column(Text, nullable=False)

    vue: Mapped[bool] = mapped_column(Boolean, default=False)
    acceptee: Mapped[bool | None] = mapped_column(Boolean)

    created_at: Mapped[datetime] = mapped_column(DateTime, server_default=func.now())


class RapportIa(Base):
    """Synthèse en langage naturel destinée à la Direction Générale."""

    __tablename__ = "rapports_ia"
    __table_args__ = {"schema": SCHEMA}

    id: Mapped[uuid.UUID] = uuid_pk()
    # NULL = rapport consolidé de tout le réseau.
    agence_code: Mapped[str | None] = mapped_column(String(20), index=True)

    date_rapport: Mapped[datetime] = mapped_column(DateTime, nullable=False, index=True)
    type: Mapped[str] = mapped_column(String(20), nullable=False)

    contenu_texte: Mapped[str] = mapped_column(Text, nullable=False)
    donnees: Mapped[dict] = mapped_column(JSONB, nullable=False)

    created_at: Mapped[datetime] = mapped_column(DateTime, server_default=func.now())
