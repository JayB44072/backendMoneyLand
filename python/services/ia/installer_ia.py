"""Installe les bibliothèques d'analyse du service IA, jusqu'à ce qu'elles
s'importent réellement.

Pourquoi un script plutôt qu'un `pip install -r` :

- **Le code de retour de pip ment.** Une coupure DNS en cours de
  téléchargement laisse un fichier verrouillé et pip peut sortir en 0 sans
  rien avoir installé. Seul l'import prouve l'installation.
- **La connexion des agences est instable.** Chaque paquet est réessayé
  plusieurs fois, avec une pause croissante entre les tentatives.
- **Les variantes serveur sont plus légères.** `opencv-python-headless` évite
  les bibliothèques graphiques inutiles sur un serveur, et les roues CPU de
  torch pèsent le quart des roues CUDA — aucune de nos agences n'a de GPU.

Relancer le script est sans risque : ce qui est déjà installé est ignoré.
"""

from __future__ import annotations

import importlib
import subprocess
import sys
import time

PYTHON = sys.executable

# (module importable, arguments pip). L'ordre va du plus léger au plus lourd :
# une coupure en fin de liste laisse quand même les capacités de base en place.
PAQUETS: list[tuple[str, list[str]]] = [
    # Analyse d'authenticité des documents. La variante « headless » n'embarque
    # pas Qt : sur un serveur sans écran, ces bibliothèques ne serviraient à rien.
    ("cv2", ["opencv-python-headless"]),
    # Scoring et détection d'anomalies.
    ("sklearn", ["scikit-learn"]),
    # Moteur d'EasyOCR. Roue CPU : ~200 Mo contre ~2,5 Go pour la version CUDA.
    ("torch", ["torch", "torchvision",
               "--index-url", "https://download.pytorch.org/whl/cpu"]),
    # Lecture des pièces (CNI, registre de commerce…).
    ("easyocr", ["easyocr"]),
    # Moteur de DeepFace. « tensorflow-cpu » évite les paquets CUDA.
    ("tensorflow", ["tensorflow-cpu", "tf-keras"]),
    # Comparaison selfie / photo de CNI.
    ("deepface", ["deepface"]),
]

TENTATIVES_MAX = 5


def installe(module: str) -> bool:
    """Vérifie qu'un module s'importe vraiment dans cet interpréteur."""
    # invalidate_caches : un paquet installé pendant la vie du processus reste
    # invisible tant que le cache d'imports n'a pas été purgé.
    importlib.invalidate_caches()
    try:
        importlib.import_module(module)
        return True
    except Exception:
        return False


def installer(args: list[str]) -> tuple[bool, str]:
    resultat = subprocess.run(
        [PYTHON, "-m", "pip", "install",
         # Réseau instable : pip retente de lui-même avant d'abandonner.
         "--retries", "10", "--timeout", "60",
         # Refuse de compiler depuis les sources : une compilation de
         # TensorFlow sur un poste d'agence prendrait des heures.
         "--prefer-binary",
         *args],
        capture_output=True,
        text=True,
        encoding="utf-8",
        errors="replace",
    )
    sortie = (resultat.stdout or "") + (resultat.stderr or "")
    return resultat.returncode == 0, sortie[-400:]


def main() -> int:
    print(f"Interpréteur : {PYTHON}\n")
    echecs: list[str] = []

    for module, args in PAQUETS:
        if installe(module):
            print(f"  [déjà là]  {module}")
            continue

        for tentative in range(1, TENTATIVES_MAX + 1):
            print(f"  [{tentative}/{TENTATIVES_MAX}] installation de {args[0]}…", flush=True)
            ok, extrait = installer(args)

            # C'est l'import qui tranche, jamais le code de retour de pip.
            if installe(module):
                print(f"  [OK]       {module}\n")
                break

            if tentative == TENTATIVES_MAX:
                print(f"  [ÉCHEC]    {module}\n{extrait}\n")
                echecs.append(module)
                break

            # Pause croissante : une coupure DNS dure rarement plus que
            # quelques secondes, inutile de marteler le réseau.
            attente = 5 * tentative
            print(f"             échec, nouvelle tentative dans {attente} s "
                  f"(pip={'0' if ok else 'erreur'})", flush=True)
            time.sleep(attente)

    print("\n─── Bilan ───")
    for module, _ in PAQUETS:
        print(f"  {module:12} {'disponible' if installe(module) else 'ABSENT'}")

    if echecs:
        print(f"\n{len(echecs)} bibliothèque(s) manquante(s) : {', '.join(echecs)}")
        return 1

    print("\nToutes les bibliothèques sont opérationnelles.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
