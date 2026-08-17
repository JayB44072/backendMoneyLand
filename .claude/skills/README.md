# Compétences installées

Guides de développement chargés automatiquement quand le sujet s'y prête.
Chaque dossier contient un `SKILL.md` avec un frontmatter décrivant les cas où
il s'applique.

**34 compétences**, sélectionnées parmi les 69 disponibles dans les dépôts
sources. Les compétences sans rapport avec MoneyLand ont été écartées :
installer tout aurait noyé les utiles.

---

## Go — services critiques (24)

Les cinq services qui touchent à l'argent sont en Go : Auth, Comptes,
Transactions, Crédits, Sync.

| Compétence | Ce qu'elle couvre |
|---|---|
| `golang-code-style` | Conventions de style |
| `golang-naming` | Nommage idiomatique |
| `golang-error-handling` | Traitement des erreurs |
| `golang-concurrency` | Goroutines, canaux, verrous |
| `golang-context` | Propagation d'annulation et de délais |
| `golang-database` | `database/sql`, transactions, verrous |
| `golang-testing` | Tests unitaires et d'intégration |
| `golang-security` | Failles courantes et parades |
| `golang-performance` | Profilage et optimisation |
| `golang-benchmark` | Mesures de performance |
| `golang-structs-interfaces` | Modélisation des types |
| `golang-documentation` | Commentaires godoc |
| `golang-lint` | `golangci-lint`, `go vet` |
| `golang-dependency-management` | Modules et versions |
| `golang-observability` | Traces, métriques, journalisation |
| `golang-troubleshooting` | Diagnostic d'incident |
| `golang-design-patterns` | Patrons applicables en Go |
| `golang-data-structures` | Choix de structures |
| `golang-how-to` | Recettes fréquentes |
| `golang-modernize` | Mise à niveau vers les versions récentes |
| `golang-stretchr-testify` | Assertions de test |
| `golang-samber-slog` | Journalisation structurée |
| `golang-swagger` | Documentation d'API |
| `golang-continuous-integration` | Intégration continue |

**Écartées** — gRPC, GraphQL, Cobra, Viper, Wire, Dig, Fx, et les autres
bibliothèques tierces : le projet n'en utilise aucune. Les réintroduire le jour
où le besoin apparaît.

---

## Node.js — services non financiers (5)

Gateway, Cotisations, Assurances, Config.

| Compétence | Ce qu'elle couvre |
|---|---|
| `node` | Bonnes pratiques Node.js |
| `nodejs-core` | Modules natifs |
| `typescript-magician` | TypeScript avancé |
| `documentation` | Rédaction de documentation technique |
| `linting-neostandard-eslint9` | Configuration ESLint 9 |

**Écartée** — `fastify` : les services sont sous Express.

---

## React (4)

Le renderer du desktop et l'application mobile.

| Compétence | Ce qu'elle couvre |
|---|---|
| `react-best-practices` | Performance et patrons React |
| `composition-patterns` | Composition de composants |
| `web-design-guidelines` | Conception d'interface |
| `react-native-skills` | Spécificités React Native |

---

## Electron (1)

L'application desktop du personnel.

| Compétence | Ce qu'elle couvre |
|---|---|
| `electron` | Processus principal, preload, sécurité |

**Écartées** — `electron-egg` et `upgradeLink` : cadres tiers non utilisés.

---

## Attributions

| Source | Licence | Auteur |
|---|---|---|
| [samber/cc-skills-golang](https://github.com/samber/cc-skills-golang) | MIT | Samuel Berthe |
| [mcollina/skills](https://github.com/mcollina/skills) | MIT | Matteo Collina |
| [vercel-labs/agent-skills](https://github.com/vercel-labs/agent-skills) | MIT | Vercel |
| [full-stack-skills/electron-skills](https://github.com/full-stack-skills/electron-skills) | Apache 2.0 | full-stack-skills |

Les textes de licence sont conservés dans `LICENCES/`. MIT et Apache 2.0
exigent tous deux que la mention de copyright accompagne les copies.

---

## Rapport avec AGENTS.md

Ces compétences **complètent** les règles du projet, elles ne les remplacent
pas. En cas de contradiction, `AGENTS.md` prime — il porte les décisions
propres à MoneyLand Finances :

- montants en `int64` / `BIGINT`, jamais en flottant ;
- code agence issu du jeton, jamais du corps de la requête ;
- messages d'erreur en français pour l'utilisateur, en anglais dans les logs ;
- consultation de la documentation officielle avant tout code.

---

## Mise à jour

Les compétences sont copiées, pas liées : elles ne se mettent pas à jour
seules. Pour rafraîchir une source :

```bash
git clone --depth 1 https://github.com/samber/cc-skills-golang.git /tmp/maj
```

Puis recopier les dossiers voulus dans `.claude/skills/`.
