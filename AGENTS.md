# Règles de développement — Backend MyMOFI

> Microservices de MoneyLand Finances.
> Consommés par l'app mobile MyMOFI (clients) et l'app desktop (personnel).

---

## ⚠️ RÈGLE ABSOLUE — Documentation officielle avant tout code

**Avant d'écrire la moindre ligne touchant une technologie ci-dessous, consulter sa documentation officielle.** Ne jamais coder de mémoire : les APIs évoluent.

### Go — services critiques (argent)
| Technologie | Documentation officielle |
|---|---|
| **Go 1.26** | https://go.dev/doc/ |
| Go — spécification | https://go.dev/ref/spec |
| Go — packages standard | https://pkg.go.dev/std |
| Go — `database/sql` | https://pkg.go.dev/database/sql |
| **GORM** | https://gorm.io/docs/ |
| GORM — transactions | https://gorm.io/docs/transactions.html |
| GORM — PostgreSQL | https://gorm.io/docs/connecting_to_the_database.html |
| **Gin** (HTTP) | https://gin-gonic.com/docs/ |
| golang-jwt | https://golang-jwt.github.io/jwt/ |
| bcrypt | https://pkg.go.dev/golang.org/x/crypto/bcrypt |

### Node.js — services non financiers
| Technologie | Documentation officielle |
|---|---|
| **Node.js 24** | https://nodejs.org/docs/latest/api/ |
| **npm** | https://docs.npmjs.com/ |
| **Express 5** | https://expressjs.com/en/5x/api.html |
| **Prisma** | https://www.prisma.io/docs |
| Prisma — schéma | https://www.prisma.io/docs/orm/prisma-schema |
| Prisma — multi-schémas | https://www.prisma.io/docs/orm/prisma-schema/data-model/multi-schema |
| **Zod** | https://zod.dev/ |

### Python — service IA
| Technologie | Documentation officielle |
|---|---|
| **Python 3.14** | https://docs.python.org/3/ |
| **FastAPI** | https://fastapi.tiangolo.com/ |
| **Pydantic v2** | https://docs.pydantic.dev/latest/ |
| **SQLAlchemy 2.0** | https://docs.sqlalchemy.org/en/20/ |
| DeepFace | https://github.com/serengil/deepface |
| EasyOCR | https://www.jaided.ai/easyocr/documentation/ |
| scikit-learn | https://scikit-learn.org/stable/user_guide.html |
| OpenCV | https://docs.opencv.org/4.x/ |

### Base de données
| Technologie | Documentation officielle |
|---|---|
| **PostgreSQL 18** | https://www.postgresql.org/docs/18/ |
| PostgreSQL — schémas | https://www.postgresql.org/docs/18/ddl-schemas.html |
| PostgreSQL — transactions | https://www.postgresql.org/docs/18/tutorial-transactions.html |
| PostgreSQL — types | https://www.postgresql.org/docs/18/datatype.html |

---

## Environnement local de ce poste

| Composant | Version | Détail |
|---|---|---|
| Go | 1.26.5 | windows/amd64 |
| Python | 3.14.0 | |
| Node.js | 24.11.1 | npm 11.6.2 |
| PostgreSQL 18 | **port 5432** | ← celui qu'on utilise |
| PostgreSQL 16 | port 5433 | non utilisé |

Base de données : `mymofi`

---

## Répartition des services

| Service | Langage | Port | Schéma BDD | Criticité |
|---|---|---|---|---|
| Gateway | Node.js | 8080 | — | Point d'entrée unique |
| Auth | Go | 8081 | `auth` | **CRITIQUE** |
| Comptes | Go | 8082 | `comptes` | **CRITIQUE** |
| Transactions | Go | 8083 | `transactions` | **CRITIQUE** |
| Crédits | Go | 8084 | `credits` | **CRITIQUE** |
| Sync | Go | 8085 | `sync` | **CRITIQUE** |
| Cotisations | Node.js | 8086 | `cotisations` | Standard |
| Assurances | Node.js | 8087 | `assurances` | Standard |
| Config | Node.js | 8088 | `preferences` | Standard |
| IA | Python | 8089 | `ia` | Standard |

Chaque service se connecte **uniquement à son propre schéma** via `search_path`.

---

## Règles de code non négociables

### Montants financiers
- **Toujours `int64` en Go, `BigInt` en Prisma, `BIGINT` en SQL** — FCFA entiers
- **Jamais de `float64`, `Float`, `NUMERIC`, `DECIMAL`** pour un montant
- Les taux d'intérêt et pourcentages sont en `DECIMAL(5,2)` / `DECIMAL(5,4)` — ce ne sont pas des montants

### Transactions BDD
Toute opération touchant un solde doit être dans une transaction ACID :
```go
err := db.Transaction(func(tx *gorm.DB) error {
    // débit + crédit + écriture du mouvement
    // si une étape échoue, GORM annule tout
    return nil
})
```

### Erreurs en Go
- Jamais `_ = err` — toute erreur est vérifiée
- Messages d'erreur destinés à l'utilisateur : en français, sans jargon technique
- Messages de log : en anglais, avec contexte

### Sécurité
- Mots de passe et codes PIN : **bcrypt** (coût 12 minimum)
- JWT signé HS256, secret en variable d'environnement, **jamais en dur**
- Toute entrée est validée avant traitement (Zod côté Node, structs + validator côté Go, Pydantic côté Python)
- Le code agence de l'utilisateur vient **du JWT**, jamais du corps de la requête

### Journalisation
Toute action sensible écrit dans `sync.journal_audit` : connexion, création de compte, validation de crédit, validation de retrait DG, modification de configuration.

---

## Seuils métier

Définis dans `preferences.configuration_systeme`, modifiables par la DG uniquement :

| Clé | Valeur par défaut |
|---|---|
| `seuil_validation_retrait_dg` | 500 000 FCFA |
| `seuil_credit_comite_general` | 1 000 000 FCFA |
| `taux_epargne_classique` | 5.00 % |
| `taux_epargne_terme` | 8.00 % |
| `valeur_part_sociale` | 1 000 FCFA |
| `seuil_similarite_visage_ia` | 0.80 |

Le code lit ces valeurs en base — **ne jamais les coder en dur** hors valeurs de repli.

---

## Résilience hors-ligne — Transactional Outbox

**Aucun Kafka, aucun RabbitMQ.**

```
1. Opération écrite en BDD locale (transaction ACID)
2. Ligne insérée dans sync.queue_sync dans LA MÊME transaction
3. Le service Sync lit la file toutes les 30 s et pousse vers le siège
4. Statut : en_attente → envoye → confirme
```

Une opération est confirmée dès qu'elle est enregistrée dans **2 des 3** destinations : BDD locale, BDD siège, email entreprise.

---

## Source de vérité organisationnelle

Agences, rôles, seuils et conditions d'adhésion sont dupliqués dans trois endroits qui doivent rester alignés :
- `mobile/moneylandApp/src/constants/organisation.ts`
- `desktop/src/partage/organisation.ts`
- `backend/shared/go/organisation/organisation.go`

Toute évolution du réseau se répercute dans les trois.
