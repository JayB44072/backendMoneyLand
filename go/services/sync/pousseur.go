package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"time"

	"gorm.io/gorm"

	"github.com/moneyland/mymofi/shared/audit"
)

// Pousseur vide la file de synchronisation vers le siège.
//
// C'est le remplaçant de Kafka/RabbitMQ : la table sync.queue_sync joue le rôle
// de file d'attente durable (pattern Transactional Outbox). Chaque opération y
// a été déposée dans la même transaction que l'écriture métier, ce qui garantit
// qu'aucune opération enregistrée localement ne peut être perdue.
type Pousseur struct {
	db           *gorm.DB
	agenceLocale string
	urlSiege     string
	client       *http.Client
	estSiege     bool
}

// Cadence de vidage de la file.
const (
	intervalleSync = 30 * time.Second
	lotMaximum     = 100
	tentativesMax  = 10
)

func NouveauPousseur(db *gorm.DB, agenceLocale, urlSiege string, estSiege bool) *Pousseur {
	return &Pousseur{
		db:           db,
		agenceLocale: agenceLocale,
		urlSiege:     urlSiege,
		estSiege:     estSiege,
		client:       &http.Client{Timeout: 20 * time.Second},
	}
}

// Demarrer lance la boucle de synchronisation en arrière-plan.
func (p *Pousseur) Demarrer() {
	if p.estSiege {
		log.Printf("sync: running at headquarters, no upstream push needed")
		return
	}

	log.Printf("sync: pushing %s -> %s every %s", p.agenceLocale, p.urlSiege, intervalleSync)

	go func() {
		// Première passe immédiate : si le poste redémarre après une coupure,
		// on ne fait pas attendre les opérations en souffrance.
		p.vider()

		ticker := time.NewTicker(intervalleSync)
		defer ticker.Stop()
		for range ticker.C {
			p.vider()
		}
	}()
}

// vider envoie au siège les opérations en attente, dans l'ordre chronologique.
func (p *Pousseur) vider() {
	var lot []audit.QueueSync

	maintenant := time.Now()
	err := p.db.
		Where("statut IN ?", []audit.StatutSync{audit.SyncEnAttente, audit.SyncEchec}).
		// On ne pousse que ses propres écritures. Sans ce filtre, un poste qui
		// aurait reçu des opérations d'une autre agence les lui renverrait :
		// la boucle ferait remonter indéfiniment les mêmes mouvements.
		Where("agence_source = ?", p.agenceLocale).
		Where("tentatives < ?", tentativesMax).
		Where("prochaine_tentative IS NULL OR prochaine_tentative <= ?", maintenant).
		Order("created_at").
		Limit(lotMaximum).
		Find(&lot).Error
	if err != nil {
		log.Printf("sync: cannot read queue: %v", err)
		return
	}

	if len(lot) == 0 {
		p.marquerEtat(AgenceEnLigne, 0, nil)
		return
	}

	envoyees := 0
	for _, op := range lot {
		if err := p.envoyer(op); err != nil {
			p.marquerEchec(op, err)
			// Le siège est injoignable : inutile d'insister sur tout le lot.
			p.marquerEtat(AgenceHorsLigne, p.compterEnAttente(), err)
			log.Printf("sync: headquarters unreachable, %d operations still queued", p.compterEnAttente())
			return
		}
		p.marquerEnvoyee(op)
		envoyees++
	}

	log.Printf("sync: pushed %d operations to headquarters", envoyees)
	p.marquerEtat(AgenceEnLigne, p.compterEnAttente(), nil)
}

// envoyer transmet une opération au siège.
func (p *Pousseur) envoyer(op audit.QueueSync) error {
	body, err := json.Marshal(map[string]any{
		"agenceSource":     op.AgenceSource,
		"schemaCible":      op.SchemaCible,
		"tableCible":       op.TableCible,
		"operation":        op.Operation,
		"enregistrementId": op.EnregistrementID,
		"payload":          op.Payload,
		"horodatage":       op.CreatedAt,
	})
	if err != nil {
		return err
	}

	req, err := http.NewRequest(http.MethodPost, p.urlSiege+"/sync/reception", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Agence-Code", p.agenceLocale)
	if cle := os.Getenv("MYMOFI_SYNC_CLE"); cle != "" {
		req.Header.Set("X-Sync-Cle", cle)
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		return fmt.Errorf("headquarters responded %d", resp.StatusCode)
	}
	return nil
}

func (p *Pousseur) marquerEnvoyee(op audit.QueueSync) {
	err := p.db.Model(&audit.QueueSync{}).Where("id = ?", op.ID).Updates(map[string]any{
		"statut": audit.SyncConfirme,
		"erreur": nil,
	}).Error
	if err != nil {
		log.Printf("sync: cannot mark operation %s as sent: %v", op.ID, err)
	}

	// Trace de confirmation côté siège — 1re des 2 destinations requises.
	p.db.Save(&ConfirmationOperation{
		QueueID:     op.ID.String(),
		Destination: DestBddSiege,
		ConfirmeLe:  time.Now(),
	})
}

// marquerEchec applique un délai de reprise croissant : 1, 2, 4… minutes,
// plafonné à une heure. Inutile de marteler un siège hors service.
func (p *Pousseur) marquerEchec(op audit.QueueSync, cause error) {
	tentatives := op.Tentatives + 1

	delai := time.Duration(1<<min(tentatives, 6)) * time.Minute
	if delai > time.Hour {
		delai = time.Hour
	}
	prochaine := time.Now().Add(delai)

	err := p.db.Model(&audit.QueueSync{}).Where("id = ?", op.ID).Updates(map[string]any{
		"statut":              audit.SyncEchec,
		"tentatives":          tentatives,
		"prochaine_tentative": prochaine,
		"erreur":              cause.Error(),
	}).Error
	if err != nil {
		log.Printf("sync: cannot mark operation %s as failed: %v", op.ID, err)
	}
}

func (p *Pousseur) compterEnAttente() int {
	var n int64
	p.db.Model(&audit.QueueSync{}).
		Where("statut IN ?", []audit.StatutSync{audit.SyncEnAttente, audit.SyncEchec}).
		Count(&n)
	return int(n)
}

func (p *Pousseur) marquerEtat(statut StatutAgenceSync, enAttente int, cause error) {
	maj := map[string]any{
		"statut":                statut,
		"operations_en_attente": enAttente,
		"updated_at":            time.Now(),
	}
	if statut == AgenceEnLigne {
		maintenant := time.Now()
		maj["derniere_sync_ok"] = maintenant
		maj["derniere_erreur"] = nil
	} else if cause != nil {
		maj["derniere_erreur"] = cause.Error()
	}

	journal := JournalSync{AgenceCode: p.agenceLocale}
	if err := p.db.Where("agence_code = ?", p.agenceLocale).
		Assign(maj).FirstOrCreate(&journal).Error; err != nil {
		log.Printf("sync: cannot update sync journal: %v", err)
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
