"""Mise en forme des valeurs destinées aux agents et aux clients."""

from __future__ import annotations


def fcfa(montant: int | float) -> str:
    """Formate un montant : ``8900`` devient ``« 8 900 FCFA »``.

    L'espace insécable fine est volontairement remplacé par une espace simple :
    certains terminaux et exports PDF la rendent mal.
    """
    return f"{int(montant):,} FCFA".replace(",", " ")


def pourcentage(valeur: float, decimales: int = 2) -> str:
    """Formate un taux : ``0.15`` devient ``« 15,00 % »``."""
    return f"{valeur * 100:.{decimales}f} %".replace(".", ",")


def niveau_risque(score: float) -> str:
    """Traduit un score sur 100 en niveau de risque.

    Les seuils correspondent aux paliers de décision du comité de crédit.
    """
    if score >= 70:
        return "faible"
    if score >= 45:
        return "moyen"
    if score >= 25:
        return "eleve"
    return "critique"


def accord(nombre: int, singulier: str, pluriel: str | None = None) -> str:
    """Accorde un mot selon le nombre : ``accord(2, "crédit")`` → ``« crédits »``."""
    if nombre <= 1:
        return singulier
    return pluriel if pluriel is not None else singulier + "s"
