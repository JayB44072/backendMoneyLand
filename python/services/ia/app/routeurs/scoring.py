"""Score de crédit et détection de fraude."""

from __future__ import annotations

import logging
from datetime import datetime, timedelta

import httpx
from fastapi import APIRouter, Depends, HTTPException
from sqlalchemy import text
from sqlalchemy.orm import Session

from ..config import reglages
from ..database import obtenir_session
from ..modeles import AlerteFraude, ScoreCreditIa
from ..schemas import (
    ReponseAnalyseTransaction, ReponseScoreCredit,
    RequestAnalyseTransaction, RequestScoreCredit,
)
from ..securite import exiger_appel_interne
from ..utils import niveau_risque

logger = logging.getLogger("ia")

routeur = APIRouter(
    prefix="/ia",
    tags=["scoring"],
    dependencies=[Depends(exiger_appel_interne)],
)


# ─── Score de crédit ────────────────────────────────────────────────────────

@routeur.post("/score-credit", response_model=ReponseScoreCredit)
def calculer_score_credit(
    request: RequestScoreCredit,
    session: Session = Depends(obtenir_session),
) -> ReponseScoreCredit:
    """Évalue le risque d'une demande de crédit sur 100 points.

    Quatre critères, pondérés selon ce qui prédit le mieux le remboursement en
    microfinance : l'historique de remboursement pèse le plus, l'ancienneté le
    moins. Le résultat est une aide à la décision — le comité tranche.
    """
    facteurs: dict[str, float | int | str] = {}
    score = 0.0

    # 1. Ancienneté du client (15 points)
    ligne = session.execute(
        text("SELECT created_at FROM comptes.clients WHERE id = :id"),
        {"id": request.client_id},
    ).first()
    if not ligne:
        raise HTTPException(status_code=404, detail="Client introuvable")

    mois_anciennete = (datetime.now() - ligne[0]).days / 30
    points_anciennete = min(15.0, mois_anciennete / 24 * 15)
    score += points_anciennete
    facteurs["anciennete_mois"] = round(mois_anciennete, 1)

    # 2. Régularité des dépôts sur les 6 derniers mois (25 points)
    depuis = datetime.now() - timedelta(days=180)
    depots = session.execute(
        text("""
            SELECT COUNT(*), COALESCE(SUM(t.montant), 0)
            FROM transactions.transactions t
            JOIN comptes.comptes_bancaires c ON c.id = t.compte_id
            WHERE c.client_id = :client
              AND t.type IN ('depot', 'depot_mobile_money')
              AND t.statut = 'confirme'
              AND t.created_at >= :depuis
        """),
        {"client": request.client_id, "depuis": depuis},
    ).first()

    nb_depots = depots[0] or 0
    total_depots = int(depots[1] or 0)
    # Un dépôt par mois sur six mois vaut la totalité des points.
    points_regularite = min(25.0, nb_depots / 6 * 25)
    score += points_regularite
    facteurs["depots_6_mois"] = nb_depots
    facteurs["total_depose_6_mois"] = total_depots

    # 3. Historique de remboursement (40 points — le critère décisif)
    credits = session.execute(
        text("""
            SELECT statut, COUNT(*)
            FROM credits.credits
            WHERE client_id = :client
            GROUP BY statut
        """),
        {"client": request.client_id},
    ).all()

    par_statut = {statut: nombre for statut, nombre in credits}
    soldes = par_statut.get("solde", 0)
    en_retard = par_statut.get("en_retard", 0)
    declasses = par_statut.get("declasse", 0)
    total_credits = sum(par_statut.values())

    if total_credits == 0:
        # Premier crédit : ni bon ni mauvais antécédent. On accorde la moitié
        # des points pour ne pas pénaliser un nouveau sociétaire.
        points_historique = 20.0
        facteurs["historique"] = "premier crédit"
    else:
        taux_reussite = soldes / total_credits
        points_historique = taux_reussite * 40
        # Un déclassement est bien plus grave qu'un simple retard.
        points_historique -= declasses * 15
        points_historique -= en_retard * 5
        points_historique = max(0.0, min(40.0, points_historique))
        facteurs["credits_soldes"] = soldes
        facteurs["credits_en_retard"] = en_retard
        facteurs["credits_declasses"] = declasses

    score += points_historique

    # 4. Capacité de remboursement (20 points)
    solde = session.execute(
        text("""
            SELECT COALESCE(SUM(solde), 0)
            FROM comptes.comptes_bancaires
            WHERE client_id = :client AND statut = 'actif'
        """),
        {"client": request.client_id},
    ).scalar() or 0

    mensualite_estimee = request.montant_demande / request.duree_mois
    # Le ratio compare l'épargne disponible à une mensualité : au-delà de trois
    # mensualités d'avance, on considère la capacité démontrée.
    ratio = (int(solde) / mensualite_estimee) if mensualite_estimee else 0
    points_capacite = min(20.0, ratio / 3 * 20)
    score += points_capacite
    facteurs["solde_total"] = int(solde)
    facteurs["mensualite_estimee"] = int(mensualite_estimee)

    score = round(max(0.0, min(100.0, score)), 2)
    niveau = niveau_risque(score)

    recommandations = {
        "faible": "Profil solide. Le dossier peut être accordé aux conditions standard.",
        "moyen": "Profil correct. Une garantie ou un montant réduit sécuriserait le dossier.",
        "eleve": "Profil risqué. Exigez une garantie solide et envisagez de réduire le montant.",
        "critique": "Profil très risqué. Le dossier n'est pas recommandé en l'état.",
    }
    recommandation = recommandations[niveau]

    enregistrement = ScoreCreditIa(
        client_id=request.client_id,
        demande_id=request.demande_id,
        score=score,
        niveau_risque=niveau,
        facteurs=facteurs,
        recommandation=recommandation,
    )
    session.add(enregistrement)
    session.commit()

    # Le score est reporté sur la demande pour que le comité le voie dans son
    # écran de vote. Un échec ici ne doit pas perdre le calcul déjà consigné.
    if request.demande_id:
        try:
            httpx.patch(
                f"{reglages.url_credits}/interne/demandes/{request.demande_id}/score-ia",
                json={"scoreIa": score, "recommandationIa": recommandation},
                headers={"X-Interne-Secret": reglages.interne_secret},
                timeout=10.0,
            )
        except httpx.HTTPError as e:
            logger.warning("ia: cannot push score to credits service: %s", e)

    return ReponseScoreCredit(
        score=score,
        niveau_risque=niveau,
        facteurs=facteurs,
        recommandation=recommandation,
    )


# ─── Détection de fraude ────────────────────────────────────────────────────

@routeur.post("/analyser-transaction", response_model=ReponseAnalyseTransaction)
def analyser_transaction(
    request: RequestAnalyseTransaction,
    session: Session = Depends(obtenir_session),
) -> ReponseAnalyseTransaction:
    """Cherche ce qui sort de l'ordinaire dans une transaction.

    L'analyse compare l'opération au comportement habituel du compte. Une
    alerte n'interrompt jamais l'opération : elle avertit un agent.
    """
    motifs: list[str] = []
    risque = 0.0

    # Montant très supérieur à l'habitude du compte
    stats = session.execute(
        text("""
            SELECT AVG(montant)::bigint, MAX(montant), COUNT(*)
            FROM transactions.transactions
            WHERE compte_id = :compte AND statut = 'confirme'
              AND created_at >= NOW() - INTERVAL '90 days'
        """),
        {"compte": request.compte_id},
    ).first()

    moyenne = int(stats[0] or 0)
    maximum = int(stats[1] or 0)
    historique = int(stats[2] or 0)

    if historique >= 5 and moyenne > 0:
        if request.montant > moyenne * 10:
            risque += 0.35
            motifs.append(f"Montant 10 fois supérieur à la moyenne habituelle ({moyenne:,} FCFA)".replace(",", " "))
        elif request.montant > moyenne * 5:
            risque += 0.20
            motifs.append("Montant nettement supérieur à la moyenne habituelle")

        if maximum > 0 and request.montant > maximum * 2:
            risque += 0.15
            motifs.append("Montant supérieur au double du record historique du compte")

    # Opération en dehors des heures d'ouverture
    if request.heure < 6 or request.heure >= 22:
        risque += 0.25
        motifs.append(f"Opération à {request.heure}h, hors des heures d'ouverture")

    # Rafale d'opérations sur un temps court
    recentes = session.execute(
        text("""
            SELECT COUNT(*)
            FROM transactions.transactions
            WHERE compte_id = :compte AND created_at >= NOW() - INTERVAL '1 hour'
        """),
        {"compte": request.compte_id},
    ).scalar() or 0

    if recentes >= 5:
        risque += 0.30
        motifs.append(f"{recentes} opérations sur ce compte dans la dernière heure")

    # Retrait depuis une agence inhabituelle
    if request.type_operation in ("retrait", "retrait_mobile_money"):
        agences = session.execute(
            text("""
                SELECT DISTINCT agence_code
                FROM transactions.transactions
                WHERE compte_id = :compte AND created_at >= NOW() - INTERVAL '180 days'
            """),
            {"compte": request.compte_id},
        ).scalars().all()

        if agences and request.agence_code not in agences:
            risque += 0.20
            motifs.append("Retrait depuis une agence jamais utilisée par ce client")

    risque = round(min(1.0, risque), 4)
    suspecte = risque >= 0.5

    if suspecte:
        session.add(AlerteFraude(
            transaction_id=request.transaction_id,
            utilisateur_id=request.utilisateur_id,
            type_alerte="transaction_inhabituelle",
            score_risque=risque,
            details={"motifs": motifs, "montant": request.montant, "heure": request.heure},
            agence_code=request.agence_code,
        ))
        session.commit()

    return ReponseAnalyseTransaction(
        suspecte=suspecte,
        score_risque=risque,
        motifs=motifs,
        message=(
            "Opération inhabituelle : vérifiez l'identité du client avant de poursuivre."
            if suspecte
            else "Aucune anomalie détectée."
        ),
    )


@routeur.get("/alertes-fraude")
def lister_alertes(
    agence_code: str | None = None,
    traitee: bool = False,
    session: Session = Depends(obtenir_session),
):
    """Alertes en attente de traitement, les plus risquées d'abord."""
    request = session.query(AlerteFraude).filter(AlerteFraude.traitee == traitee)
    if agence_code:
        request = request.filter(AlerteFraude.agence_code == agence_code)

    alertes = request.order_by(AlerteFraude.score_risque.desc()).limit(100).all()

    return [
        {
            "id": str(a.id),
            "transactionId": str(a.transaction_id) if a.transaction_id else None,
            "typeAlerte": a.type_alerte,
            "scoreRisque": float(a.score_risque),
            "details": a.details,
            "agenceCode": a.agence_code,
            "createdAt": a.created_at.isoformat(),
        }
        for a in alertes
    ]
