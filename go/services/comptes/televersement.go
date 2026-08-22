package main

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/moneyland/mymofi/shared/jwtauth"
	"github.com/moneyland/mymofi/shared/organisation"
	"github.com/moneyland/mymofi/shared/response"
)

// Téléversement des pièces justificatives.
//
// Sans lui, le mobile scannait des documents qui ne quittaient jamais le
// téléphone : le guichet ne voyait que des emplacements vides et le service IA
// n'avait rien à analyser.
//
// Les fichiers vivent dans un répertoire partagé, en dehors de la base : une
// photo de CNI en base gonflerait chaque sauvegarde et chaque réplication vers
// le siège. La base ne garde que le chemin relatif.

// tailleMaxDocument : 8 Mio. Une photo de CNI prise au téléphone pèse 2 à 4 Mio ;
// au-delà, c'est une erreur de manipulation, et une agence en 3G ne doit pas
// passer dix minutes sur un envoi.
const tailleMaxDocument = 8 << 20

// Types acceptés. La vérification porte sur les octets du fichier, pas sur
// l'extension ni sur le Content-Type annoncé : les deux se falsifient.
var signaturesAutorisees = map[string][]byte{
	".jpg": {0xFF, 0xD8, 0xFF},
	".png": {0x89, 0x50, 0x4E, 0x47},
	".pdf": {0x25, 0x50, 0x44, 0x46},
}

func repertoireDocuments() string {
	if v := os.Getenv("REPERTOIRE_DOCUMENTS"); v != "" {
		return v
	}
	return "documents"
}

// extensionDepuisSignature identifie le format réel d'après les premiers
// octets. Renvoie une erreur si le contenu ne correspond à aucun format admis.
func extensionDepuisSignature(entete []byte) (string, error) {
	for ext, signature := range signaturesAutorisees {
		if len(entete) >= len(signature) && strings.HasPrefix(string(entete), string(signature)) {
			return ext, nil
		}
	}
	return "", fmt.Errorf("format non reconnu")
}

// televerserDocument reçoit un fichier et le rattache à une pièce du dossier.
func (s *Serveur) televerserDocument(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	// Borne appliquée avant lecture : un corps de 2 Gio ne doit pas pouvoir
	// saturer la mémoire du serveur d'agence.
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, tailleMaxDocument)

	fichier, entete, err := c.Request.FormFile("fichier")
	if err != nil {
		response.Invalide(c,
			"Aucun fichier reçu, ou fichier trop volumineux (8 Mo maximum)",
			"FICHIER_MANQUANT")
		return
	}
	defer fichier.Close()

	typeDocument := strings.TrimSpace(c.Request.FormValue("typeDocument"))
	if typeDocument == "" || len(typeDocument) > 60 {
		response.Invalide(c, "Le type de document est requis", "TYPE_MANQUANT")
		return
	}

	utilisateurID, err := uuid.Parse(c.Request.FormValue("utilisateurId"))
	if err != nil {
		response.Invalide(c, "Identifiant utilisateur invalide", "ID_INVALIDE")
		return
	}

	// Un client ne dépose que ses propres pièces ; le personnel dépose pour le
	// compte d'un sociétaire de son agence.
	if claims.Role == organisation.RoleClient && claims.UtilisateurID != utilisateurID {
		response.Erreur(c, 403,
			"Vous ne pouvez déposer que vos propres pièces", "NON_AUTORISE")
		return
	}
	if claims.Role != organisation.RoleClient && claims.Role != organisation.RoleDirectionGenerale {
		var agence string
		s.db.Raw(`SELECT agence_code FROM auth.utilisateurs WHERE id = ?`, utilisateurID).Scan(&agence)
		if agence == "" || agence != claims.AgenceCode {
			response.Erreur(c, 403,
				"Ce client appartient à une autre agence", "AGENCE_NON_AUTORISEE")
			return
		}
	}

	// Le format est déduit du contenu : un exécutable renommé « photo.jpg »
	// serait refusé ici, alors qu'il passerait un contrôle d'extension.
	entetOctets := make([]byte, 8)
	n, _ := io.ReadFull(fichier, entetOctets)
	extension, err := extensionDepuisSignature(entetOctets[:n])
	if err != nil {
		response.Invalide(c,
			"Format non accepté. Envoyez une photo JPEG ou PNG, ou un PDF.",
			"FORMAT_INVALIDE")
		return
	}
	if _, err := fichier.Seek(0, io.SeekStart); err != nil {
		response.Interne(c, err, "televerserDocument/seek")
		return
	}

	// Un dossier par sociétaire, un nom tiré au sort : le nom d'origine fourni
	// par le client n'est jamais réutilisé, il pourrait contenir « ../ ».
	relatif := filepath.ToSlash(filepath.Join(
		utilisateurID.String(),
		uuid.NewString()+extension,
	))
	destination := filepath.Join(repertoireDocuments(), filepath.FromSlash(relatif))

	if err := os.MkdirAll(filepath.Dir(destination), 0o750); err != nil {
		response.Interne(c, err, "televerserDocument/mkdir")
		return
	}

	sortie, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		response.Interne(c, err, "televerserDocument/create")
		return
	}
	ecrits, err := io.Copy(sortie, fichier)
	fermeErr := sortie.Close()
	if err != nil || fermeErr != nil {
		// Ne pas laisser de fichier tronqué derrière soi : le guichet croirait
		// la pièce déposée.
		os.Remove(destination)
		response.Interne(c, err, "televerserDocument/copy")
		return
	}

	log.Printf("document stored: user=%s type=%s size=%d name=%q",
		utilisateurID, typeDocument, ecrits, entete.Filename)

	// La pièce a été pré-inscrite à l'ouverture du compte : on la complète.
	// Sinon on la crée — cas d'une pièce hors liste standard.
	var compteID *uuid.UUID
	if brut := c.Request.FormValue("compteId"); brut != "" {
		if id, err := uuid.Parse(brut); err == nil {
			compteID = &id
		}
	}

	q := s.db.Model(&DocumentKyc{}).
		Where("utilisateur_id = ? AND type_document = ?", utilisateurID, typeDocument)
	if compteID != nil {
		q = q.Where("compte_id = ?", *compteID)
	}

	res := q.Updates(map[string]any{
		"chemin_fichier": relatif,
		"valide":         false,
		"valide_par":     nil,
		"valide_le":      nil,
	})
	if res.Error != nil {
		os.Remove(destination)
		response.Interne(c, res.Error, "televerserDocument/maj")
		return
	}

	doc := DocumentKyc{
		UtilisateurID: utilisateurID,
		CompteID:      compteID,
		TypeDocument:  typeDocument,
		CheminFichier: relatif,
	}
	if res.RowsAffected == 0 {
		// Aucune ligne pré-inscrite trouvée : on supprime d'abord les éventuelles
		// lignes vides orphelines (pré-créées avec un compte_id différent ou sans
		// compte_id) pour ne pas laisser de doublons dans le dossier.
		delQ := s.db.Where("utilisateur_id = ? AND type_document = ? AND chemin_fichier = ''",
			utilisateurID, typeDocument)
		if compteID != nil {
			delQ = delQ.Where("compte_id = ?", *compteID)
		}
		delQ.Delete(&DocumentKyc{})

		if err := s.db.Create(&doc).Error; err != nil {
			os.Remove(destination)
			response.Interne(c, err, "televerserDocument/create")
			return
		}
	} else {
		s.db.Where("utilisateur_id = ? AND type_document = ?", utilisateurID, typeDocument).
			First(&doc)
	}

	// L'analyse ne doit pas faire attendre le client : elle part en arrière-plan.
	s.verifierAuthenticiteDocument(doc.ID, relatif)
	s.declencherVerificationIdentite(utilisateurID)

	response.Cree(c, doc)
}

// fichierDocument sert la pièce au personnel de l'agence.
//
// Le fichier est lu depuis le disque et non exposé par une URL statique : le
// contrôle d'agence doit s'appliquer à chaque consultation.
func (s *Serveur) fichierDocument(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	id, err := uuid.Parse(c.Param("id"))
	if err != nil {
		response.Invalide(c, "Identifiant invalide", "ID_INVALIDE")
		return
	}

	var doc DocumentKyc
	if err := s.db.First(&doc, "id = ?", id).Error; err != nil {
		response.Introuvable(c, "Document introuvable")
		return
	}
	if doc.CheminFichier == "" {
		response.Introuvable(c, "Cette pièce n'a pas encore été déposée")
		return
	}

	if claims.Role == organisation.RoleClient {
		if claims.UtilisateurID != doc.UtilisateurID {
			response.Erreur(c, 403, "Accès refusé", "NON_AUTORISE")
			return
		}
	} else if claims.Role != organisation.RoleDirectionGenerale {
		var agence string
		s.db.Raw(`SELECT agence_code FROM auth.utilisateurs WHERE id = ?`, doc.UtilisateurID).Scan(&agence)
		if agence == "" || agence != claims.AgenceCode {
			response.Erreur(c, 403, "Ce client appartient à une autre agence", "AGENCE_NON_AUTORISEE")
			return
		}
	}

	// Le chemin vient de la base, mais on le revalide : une ligne modifiée à la
	// main ne doit pas permettre de lire un fichier hors du répertoire.
	base, err := filepath.Abs(repertoireDocuments())
	if err != nil {
		response.Interne(c, err, "fichierDocument/base")
		return
	}
	cible, err := filepath.Abs(filepath.Join(base, filepath.FromSlash(doc.CheminFichier)))
	if err != nil || !strings.HasPrefix(cible, base+string(os.PathSeparator)) {
		response.Erreur(c, 400, "Référence de document invalide", "CHEMIN_INVALIDE")
		return
	}

	if _, err := os.Stat(cible); err != nil {
		response.Introuvable(c, "Le fichier de cette pièce est introuvable sur le serveur")
		return
	}

	c.File(cible)
}
