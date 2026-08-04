"""Détection des bibliothèques d'analyse installées.

DeepFace, EasyOCR et OpenCV pèsent plusieurs gigaoctets. Le service démarre
sans elles : les routes concernées renvoient alors une erreur explicite plutôt
que de faire échouer tout le service.
"""

from __future__ import annotations

from functools import lru_cache

from fastapi import HTTPException

# Fonction métier → module Python qui la porte.
MODULES = {
    "comparaison_visages": "deepface",
    "ocr": "easyocr",
    "vision": "cv2",
    "apprentissage": "sklearn",
}

# Message affiché à l'agent quand la bibliothèque manque : il doit savoir quoi
# faire, pas quel paquet Python est absent.
REPLI = {
    "comparaison_visages": (
        "La reconnaissance faciale n'est pas installée sur ce serveur. "
        "Comparez la photo de la CNI et le selfie manuellement."
    ),
    "ocr": (
        "La lecture automatique de documents n'est pas installée sur ce serveur. "
        "Saisissez les informations manuellement."
    ),
    "vision": (
        "L'analyse d'authenticité n'est pas installée sur ce serveur. "
        "Contrôlez le document à l'œil."
    ),
    "apprentissage": (
        "Les modèles d'analyse ne sont pas installés sur ce serveur."
    ),
}


@lru_cache
def modeles_disponibles() -> dict[str, bool]:
    """Indique quelles fonctions d'analyse sont opérationnelles.

    Le résultat est mis en cache : l'ensemble des modules installés ne change
    pas pendant la vie du processus.
    """
    disponibles: dict[str, bool] = {}
    for fonction, module in MODULES.items():
        try:
            __import__(module)
            disponibles[fonction] = True
        except ImportError:
            disponibles[fonction] = False
    return disponibles


def exiger(fonction: str) -> None:
    """Interrompt la requête si la bibliothèque nécessaire manque.

    Renvoie un 503 : le service est bien là, c'est la capacité qui manque.
    """
    if not modeles_disponibles().get(fonction, False):
        raise HTTPException(
            status_code=503,
            detail=REPLI.get(fonction, "Cette fonction n'est pas disponible sur ce serveur."),
        )
