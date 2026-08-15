// Package securite fournit les protections communes à tous les services HTTP :
// limitation de débit, en-têtes de sécurité, taille de corps bornée et reprise
// après panique.
package securite

import (
	"log"
	"net/http"
	"runtime/debug"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/moneyland/mymofi/shared/response"
)

// ─── Limitation de débit ─────────────────────────────────────────────────────

// seau applique l'algorithme du seau à jetons : une réserve qui se remplit à
// débit constant. Une rafale courte passe, un martèlement continu est freiné.
type seau struct {
	jetons       float64
	dernierAjout time.Time
}

// Limiteur borne le nombre de requêtes par client.
//
// Stockage en mémoire : suffisant pour un serveur tour d'agence, qui n'exécute
// qu'un seul processus par service. Une répartition sur plusieurs instances
// exigerait un compteur partagé (Redis).
type Limiteur struct {
	mu       sync.Mutex
	seaux    map[string]*seau
	capacite float64
	debit    float64 // jetons rendus par seconde
}

// NouveauLimiteur crée un limiteur autorisant `capacite` requêtes en rafale,
// puis `capacite/fenetre` requêtes par seconde en régime continu.
func NouveauLimiteur(capacite int, fenetre time.Duration) *Limiteur {
	l := &Limiteur{
		seaux:    make(map[string]*seau),
		capacite: float64(capacite),
		debit:    float64(capacite) / fenetre.Seconds(),
	}
	go l.nettoyer()
	return l
}

// autoriser consomme un jeton et indique si la requête peut passer.
func (l *Limiteur) autoriser(cle string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	maintenant := time.Now()
	s, connu := l.seaux[cle]
	if !connu {
		l.seaux[cle] = &seau{jetons: l.capacite - 1, dernierAjout: maintenant}
		return true
	}

	// Recharge proportionnelle au temps écoulé, plafonnée à la capacité.
	ecoule := maintenant.Sub(s.dernierAjout).Seconds()
	s.jetons = min(l.capacite, s.jetons+ecoule*l.debit)
	s.dernierAjout = maintenant

	if s.jetons < 1 {
		return false
	}
	s.jetons--
	return true
}

// nettoyer supprime les seaux inactifs pour que la table ne grossisse pas
// indéfiniment sous une attaque distribuée.
func (l *Limiteur) nettoyer() {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	for range ticker.C {
		l.mu.Lock()
		limite := time.Now().Add(-10 * time.Minute)
		for cle, s := range l.seaux {
			if s.dernierAjout.Before(limite) {
				delete(l.seaux, cle)
			}
		}
		l.mu.Unlock()
	}
}

// Middleware freine les requêtes trop fréquentes venant d'une même adresse.
func (l *Limiteur) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !l.autoriser(c.ClientIP()) {
			response.Erreur(c, http.StatusTooManyRequests,
				"Trop de requêtes. Patientez quelques instants.", "TROP_DE_REQUETES")
			c.Abort()
			return
		}
		c.Next()
	}
}

// MiddlewareParUtilisateur limite par compte plutôt que par adresse : plusieurs
// postes d'une agence partagent souvent la même IP publique.
func (l *Limiteur) MiddlewareParUtilisateur(cleDe func(*gin.Context) string) gin.HandlerFunc {
	return func(c *gin.Context) {
		cle := cleDe(c)
		if cle == "" {
			cle = c.ClientIP()
		}
		if !l.autoriser(cle) {
			response.Erreur(c, http.StatusTooManyRequests,
				"Trop de requêtes. Patientez quelques instants.", "TROP_DE_REQUETES")
			c.Abort()
			return
		}
		c.Next()
	}
}

// ─── En-têtes de sécurité ────────────────────────────────────────────────────

// EnTetes pose les en-têtes défensifs sur chaque réponse.
func EnTetes() gin.HandlerFunc {
	return func(c *gin.Context) {
		h := c.Writer.Header()

		// Empêche le navigateur de deviner un type MIME différent de celui
		// annoncé : neutralise l'exécution d'un JSON servi comme du script.
		h.Set("X-Content-Type-Options", "nosniff")

		// L'API n'a aucune raison d'être affichée dans un cadre.
		h.Set("X-Frame-Options", "DENY")

		// Aucune donnée de l'API ne doit fuiter par le Referer.
		h.Set("Referrer-Policy", "no-referrer")

		// Les réponses portent des soldes et des identités : jamais de cache.
		h.Set("Cache-Control", "no-store, no-cache, must-revalidate, private")
		h.Set("Pragma", "no-cache")

		// L'API ne rend pas de page : tout est verrouillé.
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")

		// Ne pas révéler la pile technique.
		h.Del("Server")
		h.Del("X-Powered-By")

		c.Next()
	}
}

// ─── Taille du corps ─────────────────────────────────────────────────────────

// TailleMaxCorps rejette les corps de requête démesurés avant qu'ils ne soient
// lus en mémoire : sans cette borne, un seul appel peut saturer le serveur.
func TailleMaxCorps(octets int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.ContentLength > octets {
			response.Erreur(c, http.StatusRequestEntityTooLarge,
				"La requête est trop volumineuse.", "REQUETE_TROP_GROSSE")
			c.Abort()
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, octets)
		c.Next()
	}
}

// ─── Reprise après panique ───────────────────────────────────────────────────

// Reprise transforme une panique en réponse 500 propre.
//
// Sans elle, une panique dans un handler fait tomber tout le service : un
// guichet entier s'arrête pour une seule requête malformée.
func Reprise() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("panic recovered on %s %s: %v\n%s",
					c.Request.Method, c.Request.URL.Path, r, debug.Stack())

				if !c.Writer.Written() {
					response.Erreur(c, http.StatusInternalServerError,
						"Une erreur est survenue. Réessayez ou contactez le support.",
						"ERREUR_INTERNE")
				}
				c.Abort()
			}
		}()
		c.Next()
	}
}

// ─── Assemblage ──────────────────────────────────────────────────────────────

// Options règle les protections d'un service.
type Options struct {
	// Requêtes autorisées par minute et par client. 0 applique 300.
	RequetesParMinute int
	// Taille maximale du corps en octets. 0 applique 2 Mo.
	TailleMaxOctets int64
}

// Appliquer pose toutes les protections dans le bon ordre.
//
// L'ordre compte : la reprise après panique doit envelopper tout le reste, et
// la limitation de débit doit précéder la lecture du corps.
func Appliquer(r *gin.Engine, opts Options) {
	if opts.RequetesParMinute <= 0 {
		opts.RequetesParMinute = 300
	}
	if opts.TailleMaxOctets <= 0 {
		opts.TailleMaxOctets = 2 << 20 // 2 Mo
	}

	limiteur := NouveauLimiteur(opts.RequetesParMinute, time.Minute)

	r.Use(Reprise())
	r.Use(EnTetes())
	r.Use(limiteur.Middleware())
	r.Use(TailleMaxCorps(opts.TailleMaxOctets))
}

func min(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
