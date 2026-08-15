"""Contrôles d'accès du service IA.

Le service n'est jamais appelé par les applications : il est appelé par les
autres microservices. Deux garde-fous en découlent.

1. Un secret partagé, comme celui de la route interne du service Config. Sans
   lui, n'importe qui sur le réseau de l'agence pourrait faire tourner la
   reconnaissance faciale ou forger un score.

2. Les chemins de fichiers reçus sont confinés à un répertoire dédié. Les
   routes reçoivent un chemin de document ; sans confinement, un appelant
   pourrait faire lire au serveur un fichier quelconque du disque — l'OCR lui
   en renverrait le contenu.
"""

from __future__ import annotations

from pathlib import Path

from fastapi import Header, HTTPException

from .config import reglages


def exiger_appel_interne(x_interne_secret: str | None = Header(default=None)) -> None:
    """Refuse tout appel qui ne vient pas d'un autre microservice.

    Posé en dépendance de routeur : toutes les routes /ia sont couvertes, la
    route /sante reste ouverte pour la supervision.
    """
    attendu = reglages.interne_secret
    if not x_interne_secret or x_interne_secret != attendu:
        raise HTTPException(
            status_code=403,
            detail="Cette fonction n'est accessible qu'aux services internes.",
        )


def resoudre_document(chemin: str) -> Path:
    """Transforme un chemin reçu en chemin réel, sous le répertoire des documents.

    Le chemin doit être relatif : un chemin absolu désignerait un fichier
    arbitraire du serveur. On vérifie après résolution, car « ../ » ne se voit
    pas toujours à l'œil dans la chaîne d'origine.
    """
    if not chemin or Path(chemin).is_absolute():
        raise HTTPException(
            status_code=400,
            detail="Référence de document invalide.",
        )

    base = Path(reglages.repertoire_documents).resolve()
    cible = (base / chemin).resolve()

    if not cible.is_relative_to(base):
        raise HTTPException(
            status_code=400,
            detail="Référence de document invalide.",
        )

    if not cible.is_file():
        raise HTTPException(status_code=400, detail="Fichier introuvable")

    return cible
