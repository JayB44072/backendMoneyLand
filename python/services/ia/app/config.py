"""Configuration du service IA.

Ne contient que des réglages : la connexion à la base vit dans ``database.py``.
"""

from __future__ import annotations

import os
from functools import lru_cache

from pydantic import Field
from pydantic_settings import BaseSettings, SettingsConfigDict


class Reglages(BaseSettings):
    """Réglages lus depuis l'environnement, avec repli sur des valeurs sûres."""

    model_config = SettingsConfigDict(
        env_file=".env",
        env_file_encoding="utf-8",
        extra="ignore",
    )

    # ─── Identité ────────────────────────────────────────────────────────────
    app_nom: str = "MyMOFI"
    institution_nom: str = "MoneyLand Finances"
    schema_bdd: str = "ia"

    # ─── Base de données ─────────────────────────────────────────────────────
    pghost: str = "localhost"
    pgport: str = "5432"
    pguser: str = "postgres"
    pgpassword: str = "postgres"
    pgdatabase: str = "mymofi"

    # ─── Services voisins ────────────────────────────────────────────────────
    url_credits: str = "http://localhost:8084"
    url_comptes: str = "http://localhost:8082"

    # ─── Appels de service à service ─────────────────────────────────────────
    # Même secret que la route interne du service Config. La valeur par défaut
    # ne vaut que pour le développement : en production, elle vient de
    # l'environnement.
    interne_secret: str = "mymofi-interne-dev"

    # Racine des pièces justificatives. Tout chemin reçu par le service est
    # résolu sous ce répertoire et jamais ailleurs.
    repertoire_documents: str = "documents"

    # ─── Seuils par défaut ───────────────────────────────────────────────────
    # La source réelle est preferences.configuration_systeme ; ces valeurs ne
    # servent que si la configuration est injoignable.
    seuil_similarite_visage: float = Field(default=0.80, ge=0.0, le=1.0)
    seuil_confiance_ocr: float = Field(default=0.70, ge=0.0, le=1.0)
    seuil_authenticite_document: float = Field(default=0.75, ge=0.0, le=1.0)

    # ─── Exécution ───────────────────────────────────────────────────────────
    mymofi_env: str = "development"
    debug_sql: bool = False

    @property
    def database_url(self) -> str:
        return (
            f"postgresql+psycopg://{self.pguser}:{self.pgpassword}"
            f"@{self.pghost}:{self.pgport}/{self.pgdatabase}"
        )

    @property
    def en_production(self) -> bool:
        return self.mymofi_env == "production"


@lru_cache
def obtenir_reglages() -> Reglages:
    """Réglages en instance unique — relus une seule fois par processus."""
    return Reglages(
        debug_sql=os.getenv("MYMOFI_DEBUG_SQL") == "1",
        seuil_similarite_visage=float(os.getenv("MYMOFI_SEUIL_VISAGE") or 0.80),
    )


reglages = obtenir_reglages()
