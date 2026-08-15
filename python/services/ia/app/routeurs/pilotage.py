"""Prévision de trésorerie, recommandations produits et rapports pour la DG."""

from __future__ import annotations

from datetime import datetime, timedelta

from fastapi import APIRouter, Depends
from sqlalchemy import text
from sqlalchemy.orm import Session

from ..database import obtenir_session
from ..modeles import PrevisionTresorerie, RapportIa, RecommandationProduit
from ..schemas import ReponsePrevision
from ..securite import exiger_appel_interne
from ..utils import accord, fcfa

routeur = APIRouter(
    prefix="/ia",
    tags=["pilotage"],
    dependencies=[Depends(exiger_appel_interne)],
)


# ─── Prévision de trésorerie ────────────────────────────────────────────────

@routeur.get("/prevision-tresorerie/{agence_code}", response_model=ReponsePrevision)
def prevoir_tresorerie(
    agence_code: str,
    jours: int = 7,
    session: Session = Depends(obtenir_session),
) -> ReponsePrevision:
    """Estime la liquidité dont une agence aura besoin.

    Méthode : moyenne des retraits nets par jour de semaine sur les 90 derniers
    jours. Les habitudes de retrait suivent le calendrier (jours de marché,
    veilles de week-end), d'où le découpage par jour plutôt qu'une moyenne
    globale.
    """
    lignes = session.execute(
        text("""
            SELECT EXTRACT(DOW FROM created_at)::int AS jour,
                   SUM(CASE WHEN type IN ('retrait', 'retrait_mobile_money')
                            THEN montant ELSE 0 END) AS retraits,
                   SUM(CASE WHEN type IN ('depot', 'depot_mobile_money')
                            THEN montant ELSE 0 END) AS depots,
                   COUNT(DISTINCT created_at::date) AS nb_jours
            FROM transactions.transactions
            WHERE agence_code = :agence
              AND statut = 'confirme'
              AND created_at >= NOW() - INTERVAL '90 days'
            GROUP BY 1
        """),
        {"agence": agence_code},
    ).all()

    if not lignes:
        return ReponsePrevision(
            agence_code=agence_code,
            besoin_estime=0,
            fourchette_basse=0,
            fourchette_haute=0,
            niveau_confiance=0.0,
            message="Pas encore assez d'historique pour établir une prévision.",
        )

    besoin_par_jour: dict[int, float] = {}
    total_jours_observes = 0

    for jour, retraits, depots, nb_jours in lignes:
        if not nb_jours:
            continue
        # Ce qui compte est le solde net : les dépôts du jour réalimentent la
        # caisse et réduisent d'autant le besoin en liquidité.
        net = (int(retraits or 0) - int(depots or 0)) / nb_jours
        besoin_par_jour[jour] = max(0.0, net)
        total_jours_observes += nb_jours

    aujourdhui = datetime.now()
    besoin_total = sum(
        besoin_par_jour.get((aujourdhui + timedelta(days=i)).weekday(), 0.0)
        for i in range(1, jours + 1)
    )

    # Plus l'historique est fourni, plus la prévision est fiable. 90 jours
    # d'observation donnent une confiance maximale de 0.9 — jamais 1.0.
    confiance = min(0.9, total_jours_observes / 90)

    # La fourchette s'élargit quand la confiance baisse.
    marge = 1.0 - confiance
    basse = int(besoin_total * (1 - marge * 0.5))
    haute = int(besoin_total * (1 + marge * 0.5))

    session.add(PrevisionTresorerie(
        agence_code=agence_code,
        date_prevision=aujourdhui + timedelta(days=jours),
        montant_prevu=int(besoin_total),
        type="besoin_liquidite",
        niveau_confiance=round(confiance, 4),
    ))
    session.commit()

    return ReponsePrevision(
        agence_code=agence_code,
        besoin_estime=int(besoin_total),
        fourchette_basse=basse,
        fourchette_haute=haute,
        niveau_confiance=round(confiance, 4),
        message=(
            f"Sur les {jours} prochains jours, prévoyez environ {fcfa(besoin_total)} "
            f"de liquidité (fourchette : {fcfa(basse)} à {fcfa(haute)})."
        ),
    )


# ─── Recommandations de produits ────────────────────────────────────────────

@routeur.post("/recommandations/{client_id}")
def calculer_recommandations(
    client_id: str,
    session: Session = Depends(obtenir_session),
):
    """Suggère les produits qui correspondent au profil du client."""
    recommandations: list[dict[str, str]] = []

    profil = session.execute(
        text("""
            SELECT COALESCE(SUM(c.solde), 0) AS solde_total,
                   COUNT(DISTINCT c.id) AS nb_comptes,
                   MIN(cl.created_at) AS depuis
            FROM comptes.comptes_bancaires c
            JOIN comptes.clients cl ON cl.id = c.client_id
            WHERE c.client_id = :client AND c.statut = 'actif'
        """),
        {"client": client_id},
    ).first()

    if not profil or not profil[2]:
        return []

    solde_total = int(profil[0] or 0)
    anciennete_mois = (datetime.now() - profil[2]).days / 30

    # Une épargne dormante mérite un meilleur taux.
    a_terme = session.execute(
        text("SELECT COUNT(*) FROM cotisations.plans_epargne WHERE client_id = :c AND type = 'a_terme' AND statut = 'actif'"),
        {"c": client_id},
    ).scalar() or 0

    if solde_total >= 100_000 and a_terme == 0:
        recommandations.append({
            "type_produit": "epargne_terme",
            "message": (
                f"Vous laissez {fcfa(solde_total)} sur votre compte. "
                "Un plan d'épargne à terme vous rapporterait 8 % par an au lieu de 5 %."
            ),
        })

    # Un client ancien et sans incident peut prétendre à un crédit.
    incidents = session.execute(
        text("SELECT COUNT(*) FROM credits.credits WHERE client_id = :c AND statut IN ('en_retard', 'declasse')"),
        {"c": client_id},
    ).scalar() or 0

    credits_en_cours = session.execute(
        text("SELECT COUNT(*) FROM credits.credits WHERE client_id = :c AND statut = 'actif'"),
        {"c": client_id},
    ).scalar() or 0

    if anciennete_mois >= 6 and incidents == 0 and credits_en_cours == 0:
        recommandations.append({
            "type_produit": "credit",
            "message": (
                "Votre historique est irréprochable. Vous êtes éligible à un crédit "
                "commercial ou agropastoral."
            ),
        })

    # La part sociale complète ouvre les droits de sociétaire.
    parts = session.execute(
        text("SELECT COALESCE(SUM(montant_total), 0) FROM cotisations.souscriptions_parts WHERE client_id = :c AND statut = 'actif'"),
        {"c": client_id},
    ).scalar() or 0

    if int(parts) < 14_000:
        reste = 14_000 - int(parts)
        recommandations.append({
            "type_produit": "parts_sociales",
            "message": (
                f"Il vous reste {fcfa(reste)} de parts sociales à souscrire pour devenir "
                "membre à part entière et percevoir des dividendes."
            ),
        })

    for r in recommandations:
        session.add(RecommandationProduit(
            client_id=client_id,
            type_produit=r["type_produit"],
            message=r["message"],
        ))
    session.commit()

    return recommandations


# ─── Rapport pour la Direction Générale ─────────────────────────────────────

@routeur.post("/rapport-journalier")
def generer_rapport(
    agence_code: str | None = None,
    session: Session = Depends(obtenir_session),
):
    """Rédige le point d'activité de la veille en langage naturel."""
    hier = (datetime.now() - timedelta(days=1)).date()
    filtre_agence = "AND t.agence_code = :agence" if agence_code else ""
    params = {"jour": hier}
    if agence_code:
        params["agence"] = agence_code

    activite = session.execute(
        text(f"""
            SELECT COUNT(*) AS nb,
                   COALESCE(SUM(CASE WHEN t.type IN ('depot', 'depot_mobile_money')
                                     THEN t.montant ELSE 0 END), 0) AS depots,
                   COALESCE(SUM(CASE WHEN t.type IN ('retrait', 'retrait_mobile_money')
                                     THEN t.montant ELSE 0 END), 0) AS retraits
            FROM transactions.transactions t
            WHERE t.created_at::date = :jour AND t.statut = 'confirme' {filtre_agence}
        """),
        params,
    ).first()

    nb_operations = int(activite[0] or 0)
    depots = int(activite[1] or 0)
    retraits = int(activite[2] or 0)

    retards = session.execute(
        text("SELECT COUNT(*) FROM credits.credits WHERE statut = 'en_retard'"),
        {},
    ).scalar() or 0

    attente_dg = session.execute(
        text("SELECT COUNT(*) FROM transactions.transactions WHERE statut = 'en_attente_validation'"),
        {},
    ).scalar() or 0

    portee = f"l'agence {agence_code}" if agence_code else "le réseau"
    phrases = [
        f"Le {hier.strftime('%d/%m/%Y')}, {portee} a enregistré {nb_operations} opération"
        f"{'s' if nb_operations > 1 else ''} confirmée{'s' if nb_operations > 1 else ''}.",
        f"Dépôts : {fcfa(depots)}. Retraits : {fcfa(retraits)}. "
        f"Solde net : {fcfa(depots - retraits)}.",
    ]
    if retards:
        phrases.append(
            f"{retards} crédit{'s' if retards > 1 else ''} en retard "
            f"nécessite{'nt' if retards > 1 else ''} une relance."
        )
    if attente_dg:
        phrases.append(
            f"{attente_dg} retrait{'s' if attente_dg > 1 else ''} "
            f"attend{'ent' if attente_dg > 1 else ''} votre validation."
        )
    if not retards and not attente_dg:
        phrases.append("Aucun point d'attention à signaler.")

    contenu = " ".join(phrases)
    donnees = {
        "nombreOperations": nb_operations,
        "totalDepots": depots,
        "totalRetraits": retraits,
        "soldeNet": depots - retraits,
        "creditsEnRetard": int(retards),
        "retraitsEnAttenteDg": int(attente_dg),
    }

    session.add(RapportIa(
        agence_code=agence_code,
        date_rapport=datetime.combine(hier, datetime.min.time()),
        type="journalier",
        contenu_texte=contenu,
        donnees=donnees,
    ))
    session.commit()

    return {"date": hier.isoformat(), "contenu": contenu, "donnees": donnees}
