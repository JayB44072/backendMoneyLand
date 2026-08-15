"""Estimation de la valeur d'un bien mis en garantie."""

from __future__ import annotations

from fastapi import APIRouter, Depends
from sqlalchemy.orm import Session

from ..database import obtenir_session
from ..modeles import EstimationGarantie
from ..schemas import ReponseEstimation, RequestEstimation
from ..securite import exiger_appel_interne
from ..utils import fcfa

routeur = APIRouter(
    prefix="/ia",
    tags=["garanties"],
    dependencies=[Depends(exiger_appel_interne)],
)


# Valeurs de référence du marché camerounais, en FCFA.
# À réviser périodiquement : ce sont des ordres de grandeur, pas des cotes.
REFERENCES = {
    "moto": {"neuf": 700_000, "duree_vie_ans": 8},
    "voiture": {"neuf": 6_000_000, "duree_vie_ans": 15},
    "tricycle": {"neuf": 1_800_000, "duree_vie_ans": 10},
    "terrain": {"prix_m2": 15_000},
    "batiment": {"prix_m2": 120_000},
    "boutique": {"prix_m2": 90_000},
    "equipement": {"neuf": 500_000, "duree_vie_ans": 10},
}

COEFFICIENT_ETAT = {
    "neuf": 1.0,
    "bon": 0.80,
    "moyen": 0.55,
    "mauvais": 0.30,
}


@routeur.post("/estimer-garantie", response_model=ReponseEstimation)
def estimer_garantie(
    request: RequestEstimation,
    session: Session = Depends(obtenir_session),
) -> ReponseEstimation:
    """Donne un ordre de grandeur de la valeur d'un bien.

    C'est une aide au dossier, jamais une expertise : l'estimation manuelle de
    l'agent reste celle qui engage l'établissement. La fourchette s'élargit
    quand les informations fournies sont incomplètes.
    """
    type_bien = request.type_garantie.strip().lower()
    reference = REFERENCES.get(type_bien)

    if reference is None:
        return ReponseEstimation(
            valeur_estimee=0,
            fourchette_basse=0,
            fourchette_haute=0,
            score_confiance=0.0,
            methode="aucune",
            message=(
                f"Aucune référence de marché pour « {request.type_garantie} ». "
                "L'estimation doit être faite manuellement."
            ),
        )

    confiance = 0.3
    methode = ""
    valeur = 0.0

    if "prix_m2" in reference:
        # Bien immobilier : la superficie fait tout.
        if request.superficie_m2:
            valeur = reference["prix_m2"] * request.superficie_m2
            confiance += 0.4
            methode = "surface x prix au m2"
        else:
            return ReponseEstimation(
                valeur_estimee=0,
                fourchette_basse=0,
                fourchette_haute=0,
                score_confiance=0.0,
                methode="aucune",
                message="Renseignez la superficie pour estimer un bien immobilier.",
            )
    else:
        # Bien mobilier : décote linéaire sur la durée de vie.
        valeur = float(reference["neuf"])
        if request.annee:
            from datetime import datetime

            age = max(0, datetime.now().year - request.annee)
            duree_vie = reference["duree_vie_ans"]
            # Un bien amorti conserve 15 % de sa valeur : il reste revendable.
            decote = max(0.15, 1.0 - (age / duree_vie))
            valeur *= decote
            confiance += 0.3
            methode = "valeur à neuf avec décote annuelle"
        else:
            methode = "valeur à neuf, année inconnue"

    # L'état constaté module l'estimation.
    if request.etat:
        coefficient = COEFFICIENT_ETAT.get(request.etat.strip().lower())
        if coefficient:
            valeur *= coefficient
            confiance += 0.2
            methode += " et état constaté"

    confiance = min(0.85, confiance)

    # Moins on est confiant, plus la fourchette est large.
    marge = 1.0 - confiance
    basse = int(valeur * (1 - marge * 0.6))
    haute = int(valeur * (1 + marge * 0.6))

    session.add(EstimationGarantie(
        garantie_id=request.garantie_id,
        valeur_estimee=int(valeur),
        fourchette_basse=basse,
        fourchette_haute=haute,
        score_confiance=round(confiance, 4),
        methode=methode,
    ))
    session.commit()

    return ReponseEstimation(
        valeur_estimee=int(valeur),
        fourchette_basse=basse,
        fourchette_haute=haute,
        score_confiance=round(confiance, 4),
        methode=methode,
        message=(
            f"Valeur estimée à {fcfa(valeur)} (fourchette : {fcfa(basse)} à {fcfa(haute)}). "
            "Cette estimation est indicative — confirmez-la par une expertise."
        ),
    )
