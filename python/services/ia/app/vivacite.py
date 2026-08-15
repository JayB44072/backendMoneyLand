"""Détection de vivacité (liveness) d'un selfie.

Une reconnaissance faciale, seule, se trompe : présentez-lui la photo d'une
carte d'identité tenue devant l'objectif, elle « reconnaît » le bon visage.
C'est la fraude la plus courante en KYC — l'attaque par présentation. Ce module
cherche les traces qui trahissent une photo de photo, ou une capture d'écran,
avant même de comparer les visages.

Aucune dépendance lourde : uniquement OpenCV et NumPy, déjà installés. On ne
prétend pas à la robustesse d'un modèle anti-spoofing dédié — l'objectif est de
lever un signal pour l'agent, jamais de rejeter automatiquement un sociétaire.
La décision reste humaine.

Trois familles d'indices :

  1. Netteté      — une photo reprise en photo perd des détails ; le flou global
                    trahit une seconde capture.
  2. Moiré        — photographier un écran fait apparaître des franges
                    d'interférence, visibles comme une énergie anormale dans les
                    hautes fréquences.
  3. Reflets      — un écran renvoie la lumière en larges plages saturées ; le
                    visage réel, non.
"""

from __future__ import annotations

from dataclasses import dataclass, field
from pathlib import Path

import cv2
import numpy as np


@dataclass
class ResultatVivacite:
    """Verdict de vivacité et indices qui l'expliquent.

    `score` va de 0 (très probablement une reproduction) à 1 (cohérent avec une
    prise de vue en direct). `verdict` traduit ce score en trois niveaux pour
    l'agent, qui tranche.
    """

    score: float
    verdict: str  # "vivant" | "douteux" | "reproduction"
    indices: dict[str, float] = field(default_factory=dict)
    message: str = ""


# En dessous de ce seuil, on parle d'une reproduction probable ; au-dessus du
# second, d'une prise en direct. Entre les deux, l'agent examine.
SEUIL_REPRODUCTION = 0.45
SEUIL_VIVANT = 0.70


def _nettete(gris: np.ndarray) -> float:
    """Variance du laplacien : elle chute quand l'image est floue.

    Une reproduction cumule deux passages par un objectif et une éventuelle
    recompression : ses contours fins disparaissent.
    """
    return float(cv2.Laplacian(gris, cv2.CV_64F).var())


def _energie_hautes_frequences(gris: np.ndarray) -> float:
    """Part d'énergie dans les hautes fréquences du spectre de Fourier.

    Le moiré d'un écran photographié y injecte des pics réguliers : une valeur
    anormalement haute signale une capture d'écran plutôt qu'un visage réel.
    """
    f = np.fft.fftshift(np.fft.fft2(gris))
    magnitude = np.abs(f)

    h, w = gris.shape
    cy, cx = h // 2, w // 2
    # Masque qui retire un disque central (basses fréquences) pour ne garder que
    # les détails fins.
    rayon = min(h, w) // 8
    y, x = np.ogrid[:h, :w]
    hautes = ((y - cy) ** 2 + (x - cx) ** 2) > rayon**2

    total = float(magnitude.sum()) or 1.0
    return float(magnitude[hautes].sum() / total)


def _saturation_reflets(bgr: np.ndarray) -> float:
    """Proportion de pixels quasi blancs : les reflets d'un écran.

    Un écran renvoie de larges plages surexposées ; un visage éclairé
    normalement en a peu.
    """
    hsv = cv2.cvtColor(bgr, cv2.COLOR_BGR2HSV)
    # Valeur très élevée + saturation très basse = blanc lavé, typique d'un
    # reflet spéculaire.
    v = hsv[:, :, 2]
    s = hsv[:, :, 1]
    reflets = np.count_nonzero((v > 240) & (s < 30))
    return float(reflets) / float(v.size)


def analyser_vivacite(chemin: str | Path) -> ResultatVivacite:
    """Évalue la probabilité qu'un selfie soit une prise de vue en direct."""
    image = cv2.imread(str(chemin))
    if image is None:
        return ResultatVivacite(
            score=0.0,
            verdict="douteux",
            message="Le fichier n'est pas une image lisible.",
        )

    gris = cv2.cvtColor(image, cv2.COLOR_BGR2GRAY)

    nettete = _nettete(gris)
    hautes_freq = _energie_hautes_frequences(gris)
    reflets = _saturation_reflets(image)

    # Le score ne retient que les deux signaux fiables :
    #
    #   - la netteté : une photo reprise en photo perd ses détails fins ; c'est
    #     le marqueur le plus robuste d'une reproduction, d'où son poids
    #     dominant.
    #   - les reflets : un écran renvoie de larges plages surexposées.
    #
    # L'énergie hautes fréquences est *rapportée* comme indice mais n'entre pas
    # dans le score : le bruit naturel d'un vrai capteur y ressemble au moiré
    # d'un écran, elle discriminerait mal. Elle aide l'agent, elle ne décide pas.
    score_nettete = min(1.0, nettete / 120.0)  # net au-delà de ~120
    score_reflets = max(0.0, 1.0 - reflets / 0.06)  # suspect au-delà de 6 %

    score = round(0.75 * score_nettete + 0.25 * score_reflets, 4)

    if score >= SEUIL_VIVANT:
        verdict = "vivant"
        message = "Le selfie est cohérent avec une prise de vue en direct."
    elif score >= SEUIL_REPRODUCTION:
        verdict = "douteux"
        message = (
            "Le selfie présente des signes ambigus. Demandez au client de "
            "reprendre la photo à la lumière, sans reflet, ou vérifiez en personne."
        )
    else:
        verdict = "reproduction"
        message = (
            "Le selfie ressemble à une photo de photo ou à une capture d'écran. "
            "Exigez une prise de vue en direct avant de valider."
        )

    return ResultatVivacite(
        score=score,
        verdict=verdict,
        indices={
            "nettete": round(nettete, 2),
            "energie_hautes_frequences": round(hautes_freq, 4),
            "saturation_reflets": round(reflets, 4),
        },
        message=message,
    )
