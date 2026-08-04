# Idempotence des opérations financières

## Le problème

Un agent enregistre un dépôt de 50 000 FCFA. Le serveur l'écrit en base, puis
la connexion tombe **avant** que la réponse n'arrive.

L'application se trouve devant une question sans réponse : l'opération a-t-elle
abouti ? Elle n'a que deux mauvaises options :

| Choix | Conséquence |
|---|---|
| Ne pas rejouer | Le dépôt est peut-être perdu — le client a donné son argent pour rien |
| Rejouer | Le dépôt est peut-être compté deux fois |

Dans le réseau MoneyLand Finances, ce cas n'a rien de théorique. Deux mécanismes
rejouent **automatiquement** les opérations :

- La file d'attente hors-ligne du mobile (`fileAttente.ts`)
- Le pousseur du service Sync, avec reprise exponentielle

Sans protection, chaque coupure réseau devenait un risque de double débit.

---

## Le principe

L'application génère une clé unique **par intention d'opération**, pas par
tentative. Toutes les tentatives d'un même dépôt portent **la même clé**.

```
Tentative 1  →  Idempotency-Key: m3x9f2-a7b4c1d8e2  →  ✓ écrit, réponse perdue
Tentative 2  →  Idempotency-Key: m3x9f2-a7b4c1d8e2  →  ↩ réponse d'origine rejouée
Tentative 3  →  Idempotency-Key: m3x9f2-a7b4c1d8e2  →  ↩ réponse d'origine rejouée
```

Un seul mouvement en base. L'agent reçoit la même référence de transaction à
chaque fois.

---

## Le mécanisme

### 1. Réservation atomique

```go
res := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&cle)
```

C'est **PostgreSQL qui arbitre**, pas le code. Un `SELECT` suivi d'un `INSERT`
laisserait passer deux requêtes simultanées entre les deux instructions. Ici,
la contrainte d'unicité tranche : une seule insertion réussit.

| `RowsAffected` | Signification | Action |
|---|---|---|
| `1` | Première tentative | On traite et on enregistre l'issue |
| `0` | La clé existe déjà | On rejoue ou on refuse |

### 2. Capture de la réponse

Gin n'expose pas le corps d'une réponse déjà envoyée. Il faut se placer entre
le handler et le réseau :

```go
capteur := &capteurReponse{ResponseWriter: c.Writer}
c.Writer = capteur
c.Next()
// capteur.corps et capteur.code contiennent maintenant la réponse
```

La réponse est stockée en `JSONB` et rejouée **octet pour octet**. L'agent
retrouve exactement la même référence, le même solde après opération.

### 3. Seuls les succès sont rejouables

```go
if capteur.code >= 200 && capteur.code < 300 {
    maj["statut"] = Terminee   // rejouable
} else {
    maj["statut"] = Echouee    // la clé est libérée
}
```

Un échec peut être passager — solde momentanément insuffisant, service voisin
indisponible. Figer cet échec condamnerait l'agent à ne jamais pouvoir
réessayer. La clé est donc libérée.

### 4. Détection de réutilisation abusive

Le corps de la requête est résumé en SHA-256 :

```go
Empreinte string `gorm:"size:64;not null"`
```

Si la même clé revient avec un corps différent — un dépôt de 5 000 puis un de
50 000 — c'est un **bug de l'application cliente**, pas une reprise. Le serveur
répond `422 CLE_REUTILISEE`.

On stocke l'empreinte et non le corps : le corps contient des données
personnelles et n'a aucune raison d'être conservé 48 heures.

---

## Les états

```
                    ┌──────────────┐
   première   ─────▶│   en_cours   │
   tentative        └──────┬───────┘
                           │
              ┌────────────┴────────────┐
              │                         │
        HTTP 2xx                   HTTP 4xx/5xx
              │                         │
              ▼                         ▼
      ┌───────────────┐         ┌──────────────┐
      │   terminee    │         │   echouee    │
      │ réponse figée │         │ clé libérée  │
      └───────────────┘         └──────────────┘
              │                         │
       rejeu → même                rejeu → 409
       réponse, 0 effet            « relancez »
```

| Rejeu sur… | Réponse | Effet |
|---|---|---|
| `terminee` | Réponse d'origine + en-tête `Idempotency-Replayed: true` | Aucun |
| `en_cours` | `409 OPERATION_EN_COURS` | Aucun |
| `echouee` | `409 REPRISE_POSSIBLE`, clé remise en `en_cours` | Aucun |
| Corps différent | `422 CLE_REUTILISEE` | Aucun |

---

## Rétention

**48 heures.** Ce n'est pas arbitraire : c'est le cas réel le plus long. Une
agence coupée du réseau vendredi soir se resynchronise lundi matin.

Une purge horaire :
- supprime les clés de plus de 48 heures ;
- passe en `echouee` les clés restées `en_cours` plus de 15 minutes — signe
  d'un processus interrompu en plein traitement, qui bloquerait sinon l'agent
  indéfiniment.

---

## Portée de la clé

La clé primaire est **composite** :

```go
Valeur        string    `gorm:"size:100;primaryKey"`
UtilisateurID uuid.UUID `gorm:"type:uuid;primaryKey"`
```

Deux agents peuvent générer la même chaîne sans interférer. Un agent ne peut pas
non plus deviner la clé d'un collègue pour lire sa réponse.

---

## Côté client

### Mobile — la clé est figée à la mise en file

```ts
export interface OperationEnAttente {
  cleIdempotence: string;   // générée une fois, réémise à chaque essai
  tentatives: number;
}
```

C'est le point crucial. Générer une nouvelle clé à chaque tentative
**annulerait toute la protection** : le serveur y verrait des opérations
distinctes.

### Desktop — une clé par appel

```ts
if (idempotent) entetes['Idempotency-Key'] = randomUUID();
```

Le desktop ne rejoue pas automatiquement. La clé protège le cas où la caissière
reclique après un délai d'attente.

---

## Routes protégées

| Route | Service | Pourquoi |
|---|---|---|
| `POST /transactions/depot` | Transactions | Argent |
| `POST /transactions/retrait` | Transactions | Argent |
| `POST /transactions/virement` | Transactions | Argent |
| `POST /cotisations/collectes` | Cotisations | Argent — cas hors-ligne le plus fréquent |

Les autres routes d'écriture (validation de compte, vote de comité) sont
naturellement idempotentes : elles vérifient l'état courant et refusent un
second traitement.

---

## Ce qui n'est pas couvert

L'en-tête est **facultatif**. Une requête sans clé passe sans protection.

C'était un choix : rendre la clé obligatoire aurait cassé tous les appels
existants. Les routes financières en envoient toujours une côté mobile et
desktop, mais un client tiers pourrait l'omettre.

**Si l'on veut fermer cette porte**, il suffit de rejeter les `POST` sans
en-tête sur les routes d'argent — le middleware est déjà en place, seule la
condition de sortie anticipée est à retirer.
