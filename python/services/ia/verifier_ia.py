"""Vérifie que les bibliothèques d'analyse s'importent réellement.

Le code de retour de pip ne prouve rien : une coupure réseau en cours de
téléchargement peut le laisser à zéro sans qu'aucun paquet ne soit posé. Seul
l'import fait foi.
"""

from __future__ import annotations

import importlib
import sys

MODULES = {
    "cv2": "authenticité des documents",
    "sklearn": "scoring et détection d'anomalies",
    "torch": "moteur d'EasyOCR",
    "easyocr": "lecture des pièces",
    "tensorflow": "moteur de DeepFace",
    "deepface": "comparaison des visages",
}


def main() -> int:
    manquants: list[str] = []

    for module, usage in MODULES.items():
        try:
            m = importlib.import_module(module)
            version = getattr(m, "__version__", "?")
            print(f"  {module:12} {version:12} {usage}")
        except Exception as e:
            print(f"  {module:12} {'ABSENT':12} {usage}  ({type(e).__name__})")
            manquants.append(module)

    print()
    if manquants:
        print(f"{len(manquants)} manquant(s) : {', '.join(manquants)}")
        return 1

    print("Toutes les bibliothèques s'importent.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
