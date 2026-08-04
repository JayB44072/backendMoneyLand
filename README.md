# Backend MyMOFI — MoneyLand Finances

Microservices consommés par l'application mobile MyMOFI (clients) et
l'application desktop (personnel).

---

## Organisation

```
backend/
├── db/
│   ├── 00_bootstrap.sql     base, schémas, rôles — aucune table
│   └── README.md            qui crée quoi
│
├── go/                      services critiques (argent)
│   ├── shared/              organisation, bdd, jwtauth, reponse, audit
│   └── services/
│       ├── auth/            :8081  identité et sessions
│       ├── comptes/         :8082  clients, comptes, KYC
│       ├── transactions/    :8083  dépôts, retraits, virements
│       ├── credits/         :8084  demandes, comités, échéanciers
│       └── sync/            :8085  résilience hors-ligne
│
├── node/                    services non financiers
│   ├── shared/              organisation.js, middleware.js
│   └── services/
│       ├── gateway/         :8080  point d'entrée unique
│       ├── cotisations/     :8086  épargnes, collectes, parts, fonds, tontines
│       ├── assurances/      :8087  produits partenaires, sinistres
│       └── config/          :8088  préférences et seuils DG
│
└── python/                  intelligence artificielle
    └── services/ia/         :8089  visages, OCR, scoring, fraude, prévisions
```

---

## Mise en route

### 1. Base de données — une seule fois par site

```bash
psql -U postgres -p 5432 -f db/00_bootstrap.sql
```

Crée la base `mymofi`, les 9 schémas et les 9 rôles. **Aucune table** : elles
viennent des ORM.

### 2. Variables d'environnement

```bash
cp .env.exemple .env
```

Renseigner au minimum `MYMOFI_JWT_SECRET` et `MYMOFI_AGENCE`.

### 3. Services Go

Le service Sync démarre en premier : il crée le schéma `sync` dont tous les
autres ont besoin pour l'audit.

```bash
cd go/services/sync && go run .
```

Puis, dans n'importe quel ordre :

```bash
cd go/services/auth && go run .
```

```bash
cd go/services/comptes && go run .
```

```bash
cd go/services/transactions && go run .
```

```bash
cd go/services/credits && go run .
```

### 4. Services Node.js

```bash
cd node/services/config && npm install && npm run prisma:push && npm start
```

```bash
cd node/services/cotisations && npm install && npm run prisma:push && npm start
```

```bash
cd node/services/assurances && npm install && npm run prisma:push && npm start
```

```bash
cd node/services/gateway && npm install && npm start
```

### 5. Service IA

```bash
cd python/services/ia && pip install -r requirements.txt && uvicorn app.main:app --port 8089
```

Les bibliothèques d'analyse (DeepFace, EasyOCR, OpenCV — environ 3 Go) sont
optionnelles :

```bash
pip install -r requirements-ia.txt
```

Sans elles, le service démarre et les routes concernées renvoient une erreur
explicite plutôt que de planter.

### 6. Vérification

```bash
curl http://localhost:8080/sante/services
```

---

## Principes tenus dans tout le code

### Montants
`int64` en Go, `BigInt` en Prisma, `BigInteger` en Python, `BIGINT` en SQL.
FCFA entiers, jamais de flottant. Les `DECIMAL(5,2)` et `DECIMAL(5,4)` sont
réservés aux **taux**, qui ne sont pas des montants.

### Écritures de solde
Toute opération touchant un solde s'exécute dans une transaction ACID avec
`SELECT … FOR UPDATE` sur le compte. Sans ce verrou, deux retraits simultanés
liraient le même solde et pourraient le faire passer en négatif.

### Origine du code agence
Il vient **du jeton JWT**, jamais du corps de la requête. Sinon un poste
compromis pourrait agir au nom d'une autre agence.

### Messages d'erreur
Destinés à l'utilisateur final : en français, sans jargon, sans détail
technique. Le détail part dans les logs.

### Seuils métier
Lus dans `preferences.configuration_systeme`, jamais codés en dur. La DG les
ajuste sans redéploiement.

| Clé | Défaut |
|---|---|
| `seuil_validation_retrait_dg` | 500 000 FCFA |
| `seuil_credit_comite_general` | 1 000 000 FCFA |
| `taux_epargne_classique` | 5,00 % |
| `taux_epargne_terme` | 8,00 % |
| `valeur_part_sociale` | 1 000 FCFA |

### Résilience hors-ligne
Aucun Kafka, aucun RabbitMQ. La table `sync.queue_sync` est la file d'attente
(Transactional Outbox) : chaque opération y est déposée dans la même
transaction que l'écriture métier. Une opération enregistrée localement ne peut
donc pas être perdue, même si internet coupe au même instant.

---

## Source de vérité organisationnelle

Agences, rôles, seuils et conditions d'adhésion sont dupliqués dans quatre
fichiers qui doivent rester alignés :

- `mobile/moneylandApp/src/constants/organisation.ts`
- `desktop/src/partage/organisation.ts`
- `backend/go/shared/organisation/organisation.go`
- `backend/node/shared/organisation.js`

Toute évolution du réseau se répercute dans les quatre.
