"""Connexion à PostgreSQL et gestion des sessions."""

from __future__ import annotations

from collections.abc import Iterator

from sqlalchemy import create_engine
from sqlalchemy.orm import Session, sessionmaker

from .config import reglages

# Le search_path enferme le service dans son schéma : il ne peut pas écrire
# chez un voisin par accident. Les lectures inter-schémas restent possibles
# en qualifiant la table (transactions.transactions, comptes.clients…).
moteur = create_engine(
    reglages.database_url,
    connect_args={"options": f"-csearch_path={reglages.schema_bdd}"},
    pool_size=10,
    max_overflow=5,
    pool_pre_ping=True,
    echo=reglages.debug_sql,
)

SessionLocale = sessionmaker(bind=moteur, autoflush=False, expire_on_commit=False)


def obtenir_session() -> Iterator[Session]:
    """Dépendance FastAPI : ouvre une session et la referme quoi qu'il arrive."""
    session = SessionLocale()
    try:
        yield session
    finally:
        session.close()


def creer_tables() -> None:
    """Crée les tables du schéma ``ia`` si elles n'existent pas."""
    from .modeles import Base

    Base.metadata.create_all(bind=moteur)
