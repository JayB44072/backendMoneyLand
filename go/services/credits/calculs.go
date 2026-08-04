package main

import (
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/moneyland/mymofi/shared/organisation"
)

// Calculs financiers du crédit.
//
// Méthode retenue : intérêt simple dégressif sur le capital restant dû, usage
// courant en microfinance camerounaise. Tous les calculs sont en FCFA entiers ;
// les arrondis se font au franc supérieur en faveur de l'établissement, et le
// reliquat d'arrondi est absorbé par la dernière échéance pour que la somme des
// échéances égale exactement le total dû.

// TauxParType donne le taux annuel appliqué selon le produit.
var TauxParType = map[organisation.TypeCredit]float64{
	organisation.CreditScolaire:     12.0,
	organisation.CreditAgropastoral: 15.0,
	organisation.CreditCommercial:   18.0,
	organisation.CreditBayamSellam:  20.0,
	organisation.CreditMotoTaxi:     18.0,
	organisation.CreditEquipement:   15.0,
	organisation.CreditImmobilier:   10.0,
	organisation.CreditDivers:       20.0,
}

const tauxParDefaut = 18.0

func tauxPour(t organisation.TypeCredit) float64 {
	if taux, ok := TauxParType[t]; ok {
		return taux
	}
	return tauxParDefaut
}

// PlanRemboursement est le résultat du calcul d'un crédit.
type PlanRemboursement struct {
	Mensualite       int64
	TotalARembourser int64
	TotalInterets    int64
	Echeances        []LigneEcheance
}

type LigneEcheance struct {
	Numero    int
	Date      string
	Capital   int64
	Interet   int64
	Total     int64
}

// CalculerPlan produit l'échéancier complet d'un crédit.
//
// Le capital est réparti à parts égales sur la durée ; l'intérêt de chaque mois
// porte sur le capital restant dû, ce qui le fait décroître mois après mois.
func CalculerPlan(montant int64, tauxAnnuel float64, dureeMois int, debut time.Time) PlanRemboursement {
	if dureeMois <= 0 {
		dureeMois = 1
	}

	tauxMensuel := tauxAnnuel / 100 / 12
	capitalParMois := montant / int64(dureeMois)
	// Le reliquat de division ira sur la dernière échéance.
	reliquatCapital := montant - capitalParMois*int64(dureeMois)

	echeances := make([]LigneEcheance, 0, dureeMois)
	var totalInterets, totalRembourse int64
	capitalRestant := montant

	for i := 1; i <= dureeMois; i++ {
		capital := capitalParMois
		if i == dureeMois {
			capital += reliquatCapital
		}

		// Arrondi au franc supérieur : on ne perd jamais de centime.
		interet := arrondiSup(float64(capitalRestant) * tauxMensuel)

		total := capital + interet
		capitalRestant -= capital
		totalInterets += interet
		totalRembourse += total

		echeances = append(echeances, LigneEcheance{
			Numero:  i,
			Date:    debut.AddDate(0, i, 0).Format("2006-01-02"),
			Capital: capital,
			Interet: interet,
			Total:   total,
		})
	}

	// Mensualité affichée : moyenne indicative, l'échéancier fait foi.
	mensualite := totalRembourse / int64(dureeMois)

	return PlanRemboursement{
		Mensualite:       mensualite,
		TotalARembourser: totalRembourse,
		TotalInterets:    totalInterets,
		Echeances:        echeances,
	}
}

// arrondiSup arrondit au franc supérieur.
func arrondiSup(v float64) int64 {
	n := int64(v)
	if v > float64(n) {
		n++
	}
	return n
}

// prochaineReference produit CRD-BSA-20260731-0001.
func prochaineReference(compteExistant int64, agenceCode string) string {
	jour := time.Now().Format("20060102")
	return fmt.Sprintf("CRD-%s-%s-%04d", agenceCode, jour, compteExistant+1)
}

// DecisionComite dépouille les votes d'un comité.
type DecisionComite struct {
	Pour       int
	Contre     int
	Abstention int
	Total      int
}

// Tranchee indique si le comité a statué, et dans quel sens.
//
// Règle : majorité simple des votes exprimés, avec un minimum de 2 votants.
// Les abstentions comptent dans le quorum mais pas dans la majorité.
func (d DecisionComite) Tranchee() (accordee bool, statue bool) {
	if d.Total < 2 {
		return false, false
	}
	exprimes := d.Pour + d.Contre
	if exprimes == 0 {
		return false, false
	}
	return d.Pour > d.Contre, true
}

func depouiller(votes []VoteComite) DecisionComite {
	var d DecisionComite
	for _, v := range votes {
		switch v.Vote {
		case VotePour:
			d.Pour++
		case VoteContre:
			d.Contre++
		case VoteAbstention:
			d.Abstention++
		}
	}
	d.Total = len(votes)
	return d
}

// statutInitial oriente la demande vers le bon comité dès sa création.
func statutInitial(comite organisation.Comite) StatutDemande {
	if comite == organisation.ComiteGeneral {
		return DemandeEnComiteGeneral
	}
	return DemandeEnComiteAgence
}

// creditDepuisDemande construit le crédit et son échéancier à partir d'une
// demande accordée.
func creditDepuisDemande(d DemandeCredit, compteID uuid.UUID) (Credit, []Echeance) {
	taux := tauxPour(d.TypeCredit)
	debut := time.Now()
	plan := CalculerPlan(d.MontantDemande, taux, d.DureeMois, debut)

	credit := Credit{
		DemandeID:        d.ID,
		ClientID:         d.ClientID,
		CompteID:         compteID,
		Montant:          d.MontantDemande,
		TauxInteret:      taux,
		DureeMois:        d.DureeMois,
		Mensualite:       plan.Mensualite,
		TotalARembourser: plan.TotalARembourser,
		Statut:           CreditActif,
		DateDebut:        debut.Format("2006-01-02"),
		DateFin:          debut.AddDate(0, d.DureeMois, 0).Format("2006-01-02"),
		AgenceCode:       d.AgenceCode,
	}

	echeances := make([]Echeance, 0, len(plan.Echeances))
	for _, l := range plan.Echeances {
		echeances = append(echeances, Echeance{
			Numero:         l.Numero,
			DateEcheance:   l.Date,
			CapitalDu:      l.Capital,
			InteretDu:      l.Interet,
			MontantTotalDu: l.Total,
			Statut:         EcheanceAVenir,
		})
	}

	return credit, echeances
}
