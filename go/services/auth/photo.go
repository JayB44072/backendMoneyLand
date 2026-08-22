package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/moneyland/mymofi/shared/jwtauth"
	"github.com/moneyland/mymofi/shared/response"
)

// Photo de profil — un client comme un membre du personnel peut en déposer
// une. Contrairement aux pièces KYC (une par type, jamais écrasée), la photo
// de profil est unique et remplacée à chaque changement : pas d'historique
// à conserver ici.

const tailleMaxPhoto = 4 << 20 // 4 Mio : largement assez pour un portrait de téléphone.

var signaturesPhoto = map[string][]byte{
	".jpg": {0xFF, 0xD8, 0xFF},
	".png": {0x89, 0x50, 0x4E, 0x47},
}

func repertoirePhotos() string {
	if v := os.Getenv("REPERTOIRE_PHOTOS"); v != "" {
		return v
	}
	return "photos"
}

func extensionPhoto(entete []byte) (string, error) {
	for ext, sig := range signaturesPhoto {
		if len(entete) >= len(sig) && strings.HasPrefix(string(entete), string(sig)) {
			return ext, nil
		}
	}
	return "", fmt.Errorf("format non reconnu")
}

// deposerPhotoProfil reçoit la photo et remplace celle déjà en place.
//
// Un seul fichier par utilisateur : le nom est déterministe (son ID), donc
// un nouvel envoi écrase l'ancien sans laisser de photos orphelines
// s'accumuler sur le disque au fil des changements d'avatar.
func (s *Serveur) deposerPhotoProfil(c *gin.Context) {
	claims := jwtauth.ClaimsDe(c)

	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, tailleMaxPhoto)

	fichier, _, err := c.Request.FormFile("fichier")
	if err != nil {
		response.Invalide(c, "Aucune photo reçue, ou fichier trop volumineux (4 Mo maximum)", "FICHIER_MANQUANT")
		return
	}
	defer fichier.Close()

	entete := make([]byte, 8)
	n, _ := io.ReadFull(fichier, entete)
	extension, err := extensionPhoto(entete[:n])
	if err != nil {
		response.Invalide(c, "Format non accepté. Envoyez une photo JPEG ou PNG.", "FORMAT_INVALIDE")
		return
	}
	if _, err := fichier.Seek(0, io.SeekStart); err != nil {
		response.Interne(c, err, "deposerPhotoProfil/seek")
		return
	}

	relatif := claims.UtilisateurID.String() + extension
	destination := filepath.Join(repertoirePhotos(), relatif)

	if err := os.MkdirAll(repertoirePhotos(), 0o750); err != nil {
		response.Interne(c, err, "deposerPhotoProfil/mkdir")
		return
	}

	// Écrase toute photo précédente, y compris si son extension différait
	// (jpg remplacé par png par exemple) : sans ce nettoyage, l'ancien
	// fichier resterait sur le disque sans être référencé par personne.
	for ext := range signaturesPhoto {
		if ext != extension {
			os.Remove(filepath.Join(repertoirePhotos(), claims.UtilisateurID.String()+ext))
		}
	}

	sortie, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		response.Interne(c, err, "deposerPhotoProfil/create")
		return
	}
	_, err = io.Copy(sortie, fichier)
	fermeErr := sortie.Close()
	if err != nil || fermeErr != nil {
		os.Remove(destination)
		response.Interne(c, err, "deposerPhotoProfil/copy")
		return
	}

	if err := s.db.Exec(`UPDATE auth.utilisateurs SET photo_profil = ? WHERE id = ?`,
		relatif, claims.UtilisateurID).Error; err != nil {
		response.Interne(c, err, "deposerPhotoProfil/maj")
		return
	}

	response.OK(c, gin.H{"photoProfil": relatif})
}

// fichierPhotoProfil sert la photo à quiconque est authentifié — un
// portrait de profil n'a pas la sensibilité d'une pièce KYC, mais reste
// derrière le jeton pour ne pas être moissonnable depuis l'extérieur.
func (s *Serveur) fichierPhotoProfil(c *gin.Context) {
	id := c.Param("id")

	var relatif *string
	if err := s.db.Raw(`SELECT photo_profil FROM auth.utilisateurs WHERE id = ?`, id).
		Scan(&relatif).Error; err != nil {
		response.Interne(c, err, "fichierPhotoProfil")
		return
	}
	if relatif == nil || *relatif == "" {
		response.Introuvable(c, "Aucune photo de profil pour cet utilisateur")
		return
	}

	base, err := filepath.Abs(repertoirePhotos())
	if err != nil {
		response.Interne(c, err, "fichierPhotoProfil/base")
		return
	}
	cible, err := filepath.Abs(filepath.Join(base, filepath.FromSlash(*relatif)))
	if err != nil || !strings.HasPrefix(cible, base+string(os.PathSeparator)) {
		response.Erreur(c, 400, "Référence de photo invalide", "CHEMIN_INVALIDE")
		return
	}

	if _, err := os.Stat(cible); err != nil {
		response.Introuvable(c, "Le fichier de cette photo est introuvable sur le serveur")
		return
	}

	c.File(cible)
}
