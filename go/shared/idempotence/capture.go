package idempotence

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
)

// capteurReponse intercepte ce que le handler écrit, pour pouvoir le rejouer
// plus tard à l'identique.
//
// Gin n'expose pas le corps d'une réponse déjà envoyée : il faut se placer
// entre le handler et le réseau.
type capteurReponse struct {
	gin.ResponseWriter
	corps []byte
	code  int
}

func (c *capteurReponse) Write(donnees []byte) (int, error) {
	// Un handler peut écrire en plusieurs fois : on accumule.
	c.corps = append(c.corps, donnees...)
	if c.code == 0 {
		c.code = http.StatusOK
	}
	return c.ResponseWriter.Write(donnees)
}

func (c *capteurReponse) WriteHeader(code int) {
	c.code = code
	c.ResponseWriter.WriteHeader(code)
}

func (c *capteurReponse) WriteString(s string) (int, error) {
	return c.Write([]byte(s))
}

// lireCorps lit le corps de la requête et le remet en place.
//
// Sans la remise en place, le handler recevrait un flux déjà consommé et ne
// verrait aucune donnée.
func lireCorps(c *gin.Context) []byte {
	if c.Request.Body == nil {
		return nil
	}
	corps, err := io.ReadAll(c.Request.Body)
	if err != nil {
		return nil
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(corps))
	return corps
}

// empreinteDe résume le corps de la requête.
//
// Sert à détecter qu'une clé a été réutilisée pour une opération différente —
// un dépôt de 5 000 puis un de 50 000 avec la même clé. On stocke l'empreinte
// plutôt que le corps : le corps contient des données personnelles et n'a
// aucune raison d'être conservé.
func empreinteDe(corps []byte) string {
	somme := sha256.Sum256(corps)
	return hex.EncodeToString(somme[:])
}
