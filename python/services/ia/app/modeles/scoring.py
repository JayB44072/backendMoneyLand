"""Modèles liés au score de crédit et à la détection de fraude."""

from __future__ import annotations

import uuid
from datetime import datetime

from sqlalchemy import BigInteger, Boolean, DateTime, Numeric, String, Text, func
from sqlalchemy.dialects.postgresql import JSONB
from sqlalchemy.orm import Mapped, mapped_column

from .base import SCHEMA, Base, uuid_pk, uuid_ref


class ScoreCreditIa(Base):
    """Score de risque calculé avant le passage en comité.

    C'est une aide à la décision : le vote du comité reste souverain.
    """

    __tablename__ = "scores_credit_ia"
    __table_args__ = {"schema": SCHEMA}

    id: Mapped[uuid.UUID] = uuid_pk()
    client_id: Mapped[uuid.UUID] = uuid_ref(index=True)
    demande_id: Mapped[uuid.UUID | None] = uuid_ref(index=True, nullable=True)

    score: Mapped[float] = mapped_column(Numeric(5, 2), nullable=False)
    niveau_risque: Mapped[str] = mapped_column(String(20), nullable=False)
    facteurs: Mapped[dict] = mapped_column(JSONB, nullable=False)
    recommandation: Mapped[str | None] = mapped_column(Text)

    created_at: Mapped[datetime] = mapped_column(DateTime, server_default=func.now())


class AlerteFraude(Base):
    """Signalement d'une transaction ou d'un comportement anormal.

    Une alerte n'interrompt jamais l'opération : elle avertit un agent.
    """

    __tablename__ = "alertes_fraude"
    __table_args__ = {"schema": SCHEMA}

    id: Mapped[uuid.UUID] = uuid_pk()
    transaction_id: Mapped[uuid.UUID | None] = uuid_ref(index=True, nullable=True)
    utilisateur_id: Mapped[uuid.UUID] = uuid_ref(index=True)

    type_alerte: Mapped[str] = mapped_column(String(100), nullable=False)
    score_risque: Mapped[float] = mapped_column(Numeric(5, 4), nullable=False)
    details: Mapped[dict] = mapped_column(JSONB, nullable=False)

    traitee: Mapped[bool] = mapped_column(Boolean, default=False, index=True)
    traite_par: Mapped[uuid.UUID | None] = uuid_ref(nullable=True)

    agence_code: Mapped[str] = mapped_column(String(20), nullable=False, index=True)
    created_at: Mapped[datetime] = mapped_column(DateTime, server_default=func.now())


class EstimationGarantie(Base):
    """Valeur estimée d'un bien mis en garantie.

    Indicative : c'est l'estimation manuelle de l'agent qui engage
    l'établissement. Les montants sont en FCFA entiers.
    """

    __tablename__ = "estimations_garanties"
    __table_args__ = {"schema": SCHEMA}

    id: Mapped[uuid.UUID] = uuid_pk()
    garantie_id: Mapped[uuid.UUID] = uuid_ref(index=True)

    valeur_estimee: Mapped[int] = mapped_column(BigInteger, nullable=False)
    fourchette_basse: Mapped[int] = mapped_column(BigInteger, nullable=False)
    fourchette_haute: Mapped[int] = mapped_column(BigInteger, nullable=False)

    score_confiance: Mapped[float] = mapped_column(Numeric(5, 4), nullable=False)
    methode: Mapped[str | None] = mapped_column(String(100))

    created_at: Mapped[datetime] = mapped_column(DateTime, server_default=func.now())
