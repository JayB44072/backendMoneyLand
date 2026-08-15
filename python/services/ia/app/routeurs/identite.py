"""Vérification d'identité — comparaison CNI / selfie, OCR, faux documents."""

from __future__ import annotations

import time
from pathlib import Path

from fastapi import APIRouter, Depends, HTTPException
from sqlalchemy.orm import Session

from ..config import reglages
from ..database import obtenir_session
from ..modeles import DetectionFauxDocument, ExtractionOcr, VerificationIdentite
from ..schemas import (
    ReponseAuthenticite, ReponseComparaisonVisages, ReponseOcr, ReponseVivacite,
    RequestAuthenticite, RequestComparaisonVisages, RequestOcr, RequestVivacite,
)
from ..securite import exiger_appel_interne, resoudre_document
from ..utils import exiger
from ..vivacite import analyser_vivacite

routeur = APIRouter(
    prefix="/ia",
    tags=["identité"],
    dependencies=[Depends(exiger_appel_interne)],
)


# Champs attendus selon la pièce : ce qui n'est pas listé n'est pas extrait.
CHAMPS_ATTENDUS = {
    "cni_recto": ["nom", "prenom", "date_naissance", "lieu_naissance", "numero_cni"],
    "cni_verso": ["date_delivrance", "date_expiration", "profession", "adresse"],
    "carte_contribuable": ["numero_contribuable", "raison_sociale", "regime"],
    "registre_commerce": ["numero_rc", "raison_sociale", "date_immatriculation"],
}


@routeur.post("/comparer-visages", response_model=ReponseComparaisonVisages)
def comparer_visages(
    request: RequestComparaisonVisages,
    session: Session = Depends(obtenir_session),
) -> ReponseComparaisonVisages:
    """Compare le visage de la CNI avec celui du selfie.

    Le résultat est consigné même en cas d'échec : un agent doit pouvoir
    comprendre pourquoi une vérification n'a pas abouti.
    """
    exiger("comparaison_visages")

    seuil = request.seuil if request.seuil is not None else reglages.seuil_similarite_visage

    photo_cni = resoudre_document(request.photo_cni_chemin)
    photo_selfie = resoudre_document(request.photo_selfie_chemin)

    # Vivacité d'abord : reconnaître le bon visage sur une photo de photo ne
    # prouve rien. On l'évalue avec OpenCV, indépendamment de DeepFace, pour que
    # le signal existe même sans reconnaissance faciale installée.
    vivacite = analyser_vivacite(photo_selfie)

    debut = time.monotonic()
    verification = VerificationIdentite(
        client_id=request.client_id,
        photo_cni_chemin=request.photo_cni_chemin,
        photo_selfie_chemin=request.photo_selfie_chemin,
        seuil_applique=seuil,
    )

    try:
        from deepface import DeepFace

        resultat = DeepFace.verify(
            img1_path=str(photo_cni),
            img2_path=str(photo_selfie),
            model_name="Facenet512",
            detector_backend="retinaface",
            enforce_detection=True,
        )

        # DeepFace renvoie une distance : plus elle est faible, plus les visages
        # se ressemblent. On la convertit en score de similarité.
        distance = float(resultat["distance"])
        distance_max = float(resultat["threshold"])
        score = max(0.0, 1.0 - (distance / distance_max)) if distance_max else 0.0
        correspondance = score >= seuil

        verification.score_similarite = round(score, 4)
        verification.resultat = correspondance
        verification.duree_ms = int((time.monotonic() - debut) * 1000)
        session.add(verification)
        session.commit()

        # Le message combine les deux verdicts : un visage qui correspond mais
        # une vivacité douteuse doit alerter l'agent, pas le rassurer.
        if not correspondance:
            message = ("Le visage du selfie ne correspond pas à celui de la CNI. "
                       "Contrôlez les pièces manuellement avant de valider le compte.")
        elif vivacite.verdict == "reproduction":
            message = ("Le visage correspond, mais le selfie ressemble à une photo "
                       "de photo. " + vivacite.message)
        elif vivacite.verdict == "douteux":
            message = ("Le visage correspond. " + vivacite.message)
        else:
            message = "Le visage du selfie correspond à celui de la CNI, prise en direct."

        return ReponseComparaisonVisages(
            correspondance=correspondance,
            score=round(score, 4),
            seuil_applique=seuil,
            message=message,
            vivacite=vivacite.verdict,
            score_vivacite=vivacite.score,
        )

    except ValueError as e:
        # DeepFace lève ValueError quand aucun visage n'est détecté.
        verification.erreur = str(e)
        verification.duree_ms = int((time.monotonic() - debut) * 1000)
        session.add(verification)
        session.commit()
        raise HTTPException(
            status_code=422,
            detail="Aucun visage n'a été détecté sur l'une des deux photos. "
                   "Demandez au client de reprendre la photo.",
        ) from e

    except Exception as e:
        verification.erreur = str(e)
        verification.duree_ms = int((time.monotonic() - debut) * 1000)
        session.add(verification)
        session.commit()
        raise HTTPException(
            status_code=500,
            detail="La vérification n'a pas pu aboutir. Contrôlez les pièces manuellement.",
        ) from e


@routeur.post("/verifier-vivacite", response_model=ReponseVivacite)
def verifier_vivacite(request: RequestVivacite) -> ReponseVivacite:
    """Évalue si un selfie est une prise de vue en direct.

    Contrôle indépendant de la reconnaissance faciale : il ne nécessite
    qu'OpenCV et fonctionne donc même quand DeepFace n'est pas installé. Utile
    dès le dépôt du selfie, avant de mobiliser le modèle de comparaison.

    Un verdict « reproduction » n'est jamais un rejet automatique : c'est un
    signal pour que l'agent exige une nouvelle prise, en personne si besoin.
    """
    exiger("vision")

    chemin = resoudre_document(request.chemin_fichier)
    resultat = analyser_vivacite(chemin)

    return ReponseVivacite(
        verdict=resultat.verdict,
        score=resultat.score,
        indices=resultat.indices,
        message=resultat.message,
    )


@routeur.post("/extraire-document", response_model=ReponseOcr)
def extraire_document(
    request: RequestOcr,
    session: Session = Depends(obtenir_session),
) -> ReponseOcr:
    """Lit une pièce justificative et en extrait les champs utiles.

    Les données extraites ne remplissent jamais la fiche client sans contrôle :
    l'agent les valide d'abord.
    """
    exiger("ocr")

    fichier = resoudre_document(request.chemin_fichier)

    try:
        import easyocr

        lecteur = easyocr.Reader(["fr"], gpu=False)
        lignes = lecteur.readtext(str(fichier), detail=1)

        # En dessous de 0,4 de confiance, le texte lu est trop incertain pour
        # être exploitable.
        textes = [texte for _, texte, confiance in lignes if confiance > 0.4]
        confiances = [confiance for _, _, confiance in lignes if confiance > 0.4]
        score_moyen = sum(confiances) / len(confiances) if confiances else 0.0

        donnees = {
            "lignes_brutes": textes,
            "champs_attendus": CHAMPS_ATTENDUS.get(request.type_document, []),
        }

        session.add(ExtractionOcr(
            client_id=request.client_id,
            document_id=request.document_id,
            type_document=request.type_document,
            donnees_extraites=donnees,
            score_confiance=round(score_moyen, 4),
        ))
        session.commit()

        controle_requis = score_moyen < reglages.seuil_confiance_ocr
        return ReponseOcr(
            donnees=donnees,
            score_confiance=round(score_moyen, 4),
            controle_manuel_requis=controle_requis,
            message=(
                "Lecture peu fiable : vérifiez chaque champ avant de valider."
                if controle_requis
                else "Document lu. Vérifiez les champs avant de valider."
            ),
        )

    except HTTPException:
        raise
    except Exception as e:
        raise HTTPException(
            status_code=500,
            detail="La lecture du document a échoué. Saisissez les informations manuellement.",
        ) from e


@routeur.post("/verifier-authenticite", response_model=ReponseAuthenticite)
def verifier_authenticite(
    request: RequestAuthenticite,
    session: Session = Depends(obtenir_session),
) -> ReponseAuthenticite:
    """Recherche les traces d'une retouche sur une pièce justificative.

    Un document signalé « suspect » n'est pas rejeté automatiquement : c'est un
    signal pour que l'agent regarde de plus près.
    """
    exiger("vision")

    chemin = resoudre_document(request.chemin_fichier)

    try:
        import cv2
        import numpy as np

        image = cv2.imread(str(chemin))
        if image is None:
            raise HTTPException(status_code=400, detail="Le fichier n'est pas une image lisible")

        gris = cv2.cvtColor(image, cv2.COLOR_BGR2GRAY)

        # Un flou marqué trahit souvent une photo d'écran ou une recompression.
        nettete = float(cv2.Laplacian(gris, cv2.CV_64F).var())

        # Une compression JPEG répétée efface les contours fins.
        bords = cv2.Canny(gris, 100, 200)
        densite_bords = float(np.count_nonzero(bords)) / bords.size

        # Un écart-type très faible signale une zone uniformisée par retouche.
        uniformite = float(np.std(gris))

        indicateurs = {
            "nettete": round(nettete, 2),
            "densite_bords": round(densite_bords, 4),
            "uniformite": round(uniformite, 2),
            "resolution": f"{image.shape[1]}x{image.shape[0]}",
        }

        # Pondération empirique : chaque indicateur hors norme retire des points.
        score = 1.0
        if nettete < 100:
            score -= 0.30
        if densite_bords < 0.02:
            score -= 0.20
        if uniformite < 30:
            score -= 0.25
        if image.shape[1] < 800:
            score -= 0.15
        score = max(0.0, min(1.0, score))

        if score >= reglages.seuil_authenticite_document:
            resultat, message = "authentique", "Aucune anomalie détectée sur ce document."
        elif score >= 0.5:
            resultat, message = "suspect", "Ce document présente des anomalies. Examinez l'original."
        else:
            resultat, message = "faux", "Ce document présente de fortes anomalies. Exigez l'original."

        session.add(DetectionFauxDocument(
            document_id=request.document_id,
            score_authenticite=round(score, 4),
            indicateurs=indicateurs,
            resultat=resultat,
        ))
        session.commit()

        return ReponseAuthenticite(
            resultat=resultat,
            score_authenticite=round(score, 4),
            indicateurs=indicateurs,
            message=message,
        )

    except HTTPException:
        raise
    except Exception as e:
        raise HTTPException(
            status_code=500,
            detail="L'analyse d'authenticité a échoué. Contrôlez le document manuellement.",
        ) from e
