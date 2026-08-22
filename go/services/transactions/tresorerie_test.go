package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/moneyland/mymofi/shared/jwtauth"
	"github.com/moneyland/mymofi/shared/organisation"
)

// Le coffre est la seule réserve d'espèces d'une agence : c'est de lui que
// sortent les retraits et les décaissements de crédit. Une erreur de signe ou
// de seuil s'y traduit directement par un guichet incapable de payer, ou par
// des billets décaissés qui n'existent pas.

func TestCoffreSousSeuil(t *testing.T) {
	cas := []struct {
		nom     string
		solde   int64
		seuil   int64
		attendu bool
	}{
		{"coffre plein", 3_000_000, 500_000, false},
		{"juste au-dessus du seuil", 500_001, 500_000, false},
		// Le seuil est un plancher à ne pas franchir, pas une valeur interdite :
		// s'arrêter pile dessus reste acceptable.
		{"exactement au seuil", 500_000, 500_000, false},
		{"juste en dessous", 499_999, 500_000, true},
		{"coffre à sec", 0, 500_000, true},
		{"seuil désactivé", 0, 0, false},
	}

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			coffre := CoffreAgence{Solde: c.solde, SeuilAlerte: c.seuil}
			if obtenu := coffre.SousSeuil(); obtenu != c.attendu {
				t.Errorf("SousSeuil() = %v, attendu %v (solde %d, seuil %d)",
					obtenu, c.attendu, c.solde, c.seuil)
			}
		})
	}
}

func TestDotationsReseau(t *testing.T) {
	// La réserve du siège sert à réapprovisionner toutes les autres agences :
	// si elle ne dépassait pas la dotation d'une agence, elle ne pourrait pas
	// dépanner ne serait-ce qu'un site.
	if DotationSiege <= DotationAgence {
		t.Errorf("la réserve du siège (%d) doit dépasser la dotation d'une agence (%d)",
			DotationSiege, DotationAgence)
	}

	// Une agence doit ouvrir au-dessus de son seuil d'alerte, sinon elle
	// déclencherait une demande d'approvisionnement dès sa création.
	if DotationAgence <= SeuilAlerteDefaut {
		t.Errorf("la dotation d'agence (%d) doit dépasser le seuil d'alerte (%d)",
			DotationAgence, SeuilAlerteDefaut)
	}
}

// ─── Arbitrage des fonds ─────────────────────────────────────────────────────

// Approuver un approvisionnement, c'est déplacer des millions entre agences.
// Le seul garde-fou est le contrôle de rôle : ces cas vérifient qu'aucun
// détenteur d'un compte d'agence ne peut signer sa propre demande.

func requeteAvecClaims(role organisation.Role, agence string) (*httptest.ResponseRecorder, *gin.Context) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/tresorerie/demandes/x/traitement", nil)
	c.Set(jwtauth.CleClaims, &jwtauth.Claims{
		UtilisateurID: uuid.New(),
		Role:          role,
		AgenceCode:    agence,
	})
	return rec, c
}

func TestExigerArbitreTresorerie(t *testing.T) {
	siege := organisation.Siege().Code

	// Une agence ordinaire, distincte du siège, pour éprouver le cas du
	// représentant qui signerait pour son propre site.
	var agenceOrdinaire string
	for _, a := range organisation.Agences {
		if a.Code != siege {
			agenceOrdinaire = a.Code
			break
		}
	}
	if agenceOrdinaire == "" {
		t.Fatal("le réseau doit compter au moins une agence hors siège")
	}

	cas := []struct {
		nom     string
		role    organisation.Role
		agence  string
		autoris bool
	}{
		{"direction générale", organisation.RoleDirectionGenerale, siege, true},
		// La DG arbitre pour tout le réseau : son code d'agence ne doit pas
		// la restreindre.
		{"direction générale détachée", organisation.RoleDirectionGenerale, agenceOrdinaire, true},
		{"représentant au siège", organisation.RoleRepresentantDirecteur, siege, true},
		// Cas central : il approuverait le réapprovisionnement de sa propre
		// agence, donc sa propre demande.
		{"représentant en agence", organisation.RoleRepresentantDirecteur, agenceOrdinaire, false},
		{"directeur d'agence", organisation.RoleDirecteurAgence, agenceOrdinaire, false},
		{"directeur du siège", organisation.RoleDirecteurAgence, siege, false},
		{"caissière", organisation.RoleCaissiere, siege, false},
		{"guichetière", organisation.RoleGuichetiere, siege, false},
		{"client", organisation.RoleClient, siege, false},
	}

	middleware := exigerArbitreTresorerie()

	for _, c := range cas {
		t.Run(c.nom, func(t *testing.T) {
			rec, ctx := requeteAvecClaims(c.role, c.agence)
			middleware(ctx)

			passe := !ctx.IsAborted()
			if passe != c.autoris {
				t.Errorf("autorisé = %v, attendu %v (statut %d)", passe, c.autoris, rec.Code)
			}
			if !c.autoris && rec.Code != http.StatusForbidden {
				t.Errorf("statut = %d, attendu 403", rec.Code)
			}
		})
	}
}

func TestExigerArbitreTresorerieSansJeton(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/tresorerie/coffres", nil)

	exigerArbitreTresorerie()(ctx)

	if !ctx.IsAborted() {
		t.Fatal("une requête sans jeton doit être interrompue")
	}
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("statut = %d, attendu 401", rec.Code)
	}
}
