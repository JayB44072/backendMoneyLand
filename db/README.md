# Base de données — qui crée quoi

## Le SQL ne crée AUCUNE table

`00_bootstrap.sql` ne contient pas un seul `CREATE TABLE`. Il crée uniquement ce
qu'un ORM ne sait pas créer :

| Élément | Créé par | Pourquoi |
|---|---|---|
| Base `mymofi` | SQL | Un ORM se connecte à une base existante, il ne la crée pas |
| Extension `pgcrypto` | SQL | Nécessaire pour `gen_random_uuid()` |
| Les 9 schémas | SQL | GORM et Prisma créent des tables **dans** un schéma, pas le schéma lui-même |
| Les 9 rôles PostgreSQL | SQL | Cloisonnement : chaque service ne voit que son schéma |
| **Toutes les tables** | **ORM** | Modèles Go / Prisma / SQLAlchemy |
| **Tous les index** | **ORM** | Déclarés dans les modèles |
| **Toutes les contraintes** | **ORM** | Déclarées dans les modèles |

C'est un fichier à exécuter **une seule fois** par site, puis on n'y retouche plus.

---

## Où sont les modèles

### Go — GORM
Un fichier `modeles.go` par service, avec les tags GORM :

```
go/services/auth/modeles.go          → Utilisateur, Session, TokenReinitialisation
go/services/comptes/modeles.go       → Client, CompteBancaire, DocumentKyc,
                                        MembreAssociation, DirigeantEntreprise
go/services/transactions/modeles.go  → Transaction
go/services/credits/modeles.go       → DemandeCredit, VoteComite, Credit,
                                        Echeance, GarantieCredit
go/services/sync/modeles.go          → JournalSync, ConfirmationOperation
go/shared/audit/audit.go             → JournalAudit, QueueSync
```

Les tables sont créées au démarrage du service par `db.AutoMigrate(...)`
dans son `main.go`.

### Node.js — Prisma
Un `schema.prisma` par service :

```
node/services/cotisations/prisma/schema.prisma  → 11 modèles
node/services/assurances/prisma/schema.prisma   → 4 modèles
node/services/config/prisma/schema.prisma       → 2 modèles
```

Tables créées par `npm run prisma:push`.

### Python — SQLAlchemy
```
python/services/ia/app/modeles.py   → 9 modèles
```

Tables créées par `Base.metadata.create_all(engine)` au démarrage.

---

## Ordre de démarrage

```bash
# 1. Une seule fois : créer base, schémas et rôles
psql -U postgres -p 5432 -f db/00_bootstrap.sql
```

```bash
# 2. Le service Sync en premier : il possède le schéma sync,
#    dont tous les autres services ont besoin pour l'audit
cd go/services/sync && go run .
```

Ensuite les autres services, dans n'importe quel ordre — chacun crée ses propres
tables au démarrage.

---

## Règle des montants

Tous les montants sont en **FCFA entiers** :

| Couche | Type |
|---|---|
| PostgreSQL | `BIGINT` |
| Go / GORM | `int64` |
| Prisma | `BigInt` |
| Python | `BigInteger` |
| TypeScript | `number` |

Jamais de `float`, `NUMERIC` ou `DECIMAL` pour un montant. Les `DECIMAL(5,2)`
et `DECIMAL(5,4)` du schéma sont réservés aux **taux** (intérêt, commission,
score IA) — ce ne sont pas des montants.
