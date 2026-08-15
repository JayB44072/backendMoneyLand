package main

import (
	"encoding/json"
	"os"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/moneyland/mymofi/shared/audit"
	"github.com/moneyland/mymofi/shared/jwtauth"
	"github.com/moneyland/mymofi/shared/organisation"
	"github.com/moneyland/mymofi/shared/response"
)

type Serveur struct {
	db       *gorm.DB
	pousseur *Pousseur
	estSiege bool
}

// ─── Réception au siège ─────────────────────────────────────────────────────

type requeteReception struct {
	AgenceSource     string          `json:"agenceSource" binding:"required"`
	SchemaCible      string          `json:"schemaCible" binding:"required"`
	TableCible       string          `json:"tableCible" binding:"required"`
	Operation        string          `json:"operation" binding:"required"`
	EnregistrementID string          `json:"enregistrementId" binding:"required"`
	Payload          json.RawMessage `json:"payload" binding:"required"`
	Horodatage       time.Time       `json:"horodatage"`
}

// recevoir accueille une opération poussée par une agence.
//
// Seul le siège expose cette route. L'authentification se fait par clé
// partagée sur le tunnel VPN — les agences n'ont pas de session utilisateur
// pour la synchronisation machine à machine.
func (s *Serveur) recevoir(c *gin.Context) {
	if !s.estSiege {
		response.Erreur(c, 400, "Ce poste n'est pas le siège", "PAS_LE_SIEGE")
		return
	}

	if cle := os.Getenv("MYMOFI_SYNC_CLE"); cle != "" && c.GetHeader("X-Sync-Cle") != cle {
		response.Erreur(c, 401, "Clé de synchronisation invalide", "CLE_INVALIDE")
		return
	}

	var req requeteReception
	if err := c.ShouldBindJSON(&req); err != nil {
		response.Invalide(c, "Charge de synchronisation incomplète", "CHARGE_INVALIDE")
		return
	}

	if !organisation.CodeAgenceValide(req.AgenceSource) {
		response.Invalide(c, "Agence source inconnue du réseau", "AGENCE_INCONNUE")
		return
	}

	enregistrementID, err := uuid.Parse(req.EnregistrementID)
	if err != nil {
		response.Invalide(c, "Identifiant d'enregistrement invalide", "ID_INVALIDE")
		return
	}

	// L'opération entre en attente d'application : c'est l'Applicateur qui la
	// reportera dans les tables métier, puis la passera à « confirme ».
	//
	// Cette séparation évite qu'une charge malformée fasse échouer la requête
	// de l'agence : elle est acceptée, rangée, et son échec éventuel reste
	// local au siège.
	entree := audit.QueueSync{
		AgenceSource:     req.AgenceSource,
		SchemaCible:      req.SchemaCible,
		TableCible:       req.TableCible,
		Operation:        audit.OperationSync(req.Operation),
		EnregistrementID: enregistrementID,
		Payload:          req.Payload,
		Statut:           audit.SyncEnAttente,
	}

	err = s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&entree).Error; err != nil {
			return err
		}

		maintenant := time.Now()
		journal := JournalSync{AgenceCode: req.AgenceSource}
		return tx.Where("agence_code = ?", req.AgenceSource).Assign(map[string]any{
			"statut":           AgenceEnLigne,
			"derniere_sync_ok": maintenant,
			"derniere_erreur":  nil,
			"updated_at":       maintenant,
		}).FirstOrCreate(&journal).Error
	})
	if err != nil {
		response.Interne(c, err, "recevoir")
		return
	}

	response.OK(c, gin.H{"recu": true, "id": entree.ID})
}

// ─── Consultation de l'état du réseau ───────────────────────────────────────

func (s *Serveur) etat(c *gin.Context) {
	var journaux []JournalSync
	if err := s.db.Order("agence_code").Find(&journaux).Error; err != nil {
		response.Interne(c, err, "etat")
		return
	}

	// Les agences jamais synchronisées n'ont pas encore de ligne : on les
	// affiche quand même pour que la DG voie tout le réseau.
	connues := make(map[string]bool, len(journaux))
	for _, j := range journaux {
		connues[j.AgenceCode] = true
	}
	for _, a := range organisation.Agences {
		if !connues[a.Code] {
			journaux = append(journaux, JournalSync{
				AgenceCode: a.Code,
				Statut:     AgenceHorsLigne,
			})
		}
	}

	// Une agence silencieuse depuis plus de 3 cycles est considérée hors ligne.
	seuil := time.Now().Add(-3 * intervalleSync)
	for i := range journaux {
		if journaux[i].Statut == AgenceEnLigne &&
			(journaux[i].DerniereSyncOk == nil || journaux[i].DerniereSyncOk.Before(seuil)) {
			journaux[i].Statut = AgenceHorsLigne
		}
	}

	response.OK(c, journaux)
}

// forcer déclenche un vidage immédiat de la file, sans attendre le cycle.
func (s *Serveur) forcer(c *gin.Context) {
	if s.estSiege {
		response.Invalide(c, "Le siège n'a pas de file à pousser", "PAS_APPLICABLE")
		return
	}

	avant := s.pousseur.compterEnAttente()
	s.pousseur.vider()
	apres := s.pousseur.compterEnAttente()

	response.OK(c, gin.H{
		"operationsEnvoyees":  avant - apres,
		"operationsRestantes": apres,
	})
}

// fileAttente donne le détail des opérations en souffrance — utile pour
// diagnostiquer une agence bloquée.
func (s *Serveur) fileAttente(c *gin.Context) {
	var operations []audit.QueueSync
	err := s.db.
		Where("statut IN ?", []audit.StatutSync{audit.SyncEnAttente, audit.SyncEchec}).
		Order("created_at").
		Limit(200).
		Find(&operations).Error
	if err != nil {
		response.Interne(c, err, "fileAttente")
		return
	}
	response.OK(c, operations)
}

// ─── Battement de cœur ──────────────────────────────────────────────────────

// heartbeat permet à une agence de signaler qu'elle est vivante même quand elle
// n'a rien à remonter.
func (s *Serveur) heartbeat(c *gin.Context) {
	if cle := os.Getenv("MYMOFI_SYNC_CLE"); cle != "" && c.GetHeader("X-Sync-Cle") != cle {
		response.Erreur(c, 401, "Clé de synchronisation invalide", "CLE_INVALIDE")
		return
	}

	agence := c.GetHeader("X-Agence-Code")
	if !organisation.CodeAgenceValide(agence) {
		response.Invalide(c, "Agence inconnue du réseau", "AGENCE_INCONNUE")
		return
	}

	maintenant := time.Now()
	journal := JournalSync{AgenceCode: agence}
	err := s.db.Where("agence_code = ?", agence).Assign(map[string]any{
		"statut":           AgenceEnLigne,
		"derniere_sync_ok": maintenant,
		"updated_at":       maintenant,
	}).FirstOrCreate(&journal).Error
	if err != nil {
		response.Interne(c, err, "heartbeat")
		return
	}

	response.OK(c, gin.H{"statut": "ok"})
}

// ─── Journal d'audit ────────────────────────────────────────────────────────

func (s *Serveur) journalAudit(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	q := s.db.Model(&audit.JournalAudit{})
	if claims.Role != organisation.RoleDirectionGenerale {
		q = q.Where("agence_code = ?", claims.AgenceCode)
	}
	if action := c.Query("action"); action != "" {
		q = q.Where("action = ?", action)
	}

	var entrees []audit.JournalAudit
	if err := q.Order("created_at DESC").Limit(200).Find(&entrees).Error; err != nil {
		response.Interne(c, err, "journalAudit")
		return
	}
	response.OK(c, entrees)
}
