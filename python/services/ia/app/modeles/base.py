"""Socle commun aux modèles SQLAlchemy du service IA."""

from __future__ import annotations

import uuid

from sqlalchemy.dialects.postgresql import UUID
from sqlalchemy.orm import DeclarativeBase, Mapped, mapped_column

from ..config import reglages

SCHEMA = reglages.schema_bdd


class Base(DeclarativeBase):
    """Classe de base — toutes les tables vivent dans le schéma ``ia``."""


def uuid_pk() -> Mapped[uuid.UUID]:
    """Clé primaire UUID générée côté application.

    Un UUID reste unique même quand plusieurs agences travaillent hors ligne
    en même temps, contrairement à une séquence.
    """
    return mapped_column(UUID(as_uuid=True), primary_key=True, default=uuid.uuid4)


def uuid_ref(*, index: bool = False, nullable: bool = False) -> Mapped[uuid.UUID]:
    """Référence à un enregistrement d'un autre schéma.

    Volontairement sans contrainte de clé étrangère : les schémas appartiennent
    à des microservices distincts, chacun maître de ses tables.
    """
    return mapped_column(UUID(as_uuid=True), nullable=nullable, index=index)
