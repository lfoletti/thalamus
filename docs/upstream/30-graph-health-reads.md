# 30. `graph_health` lit ses dates en texte et trie les arêtes en Go

**Statut** : fusionnée le 6 décembre 2026 (#291, eb0ecbb), publiée dans v2.179.3. Branche `co-49-graph-health-reads` du fork (tête beb1aa9), base `main` 2e9dba2 (v2.179.2). **Taille** : 49 lignes hors tests, 132 lignes de tests. **Dépend de** : rien. **Motivée par** : l'issue #226 ; le mainteneur a demandé une mesure de `graph_health` avec un profil avant toute correction.

## La mesure

Copie du cerveau ai-governance (`gov41.db` : 411 066 nœuds, 1 065 468 arêtes, 4 Go), Mac mini, cache chaud, `main` 2e9dba2 :

| contrôle | durée |
| :- | -: |
| croissance par producteur | 3,6 s |
| invariants temporels | 2,1 s |
| degrés | 1,2 s |
| remplacements | 0,5 s |

Le profil met 79 % du temps sous `pread`, mais un cache de 512 Mo ou `mmap_size` ne changent rien. Mesurées seules, par le même pilote, les requêtes montrent deux coûts :

1. Le pilote modernc.org/sqlite convertit chaque colonne déclarée `TIMESTAMP` en `time.Time`. Sur `graph_edges`, `SELECT recorded_at, created_at` prend 1,33 s ; les mêmes colonnes lues par `CAST(… AS TEXT)`, 0,52 s.
2. `ORDER BY id` dans le contrôle temporel parcourt l'index de clé primaire et relit chaque ligne : 1,27 à 1,89 s, contre 0,70 à 0,86 s pour le parcours de la table.

## La correction

- `healthTime(col)` : sur SQLite, `CAST(col AS TEXT)` ; `nullableTime` lit le texte par `parseStoreTime`. PostgreSQL garde la colonne. Employé par la croissance (`recorded_at`, `created_at`) et les remplacements (`valid_to`, `retracted_at` de `graph_edge_history`).
- Le contrôle temporel lit les arêtes dans l'ordre de stockage et les trie par identifiant en Go, ordre des octets, qui est celui de la collation `BINARY` de SQLite.

Le rapport ne change pas : rapports JSON de `main` et de la branche identiques octet pour octet sur la copie.

## Mesures

Six appels de chaque côté, alternés : médiane 7,54 s sur `main`, 6,74 s sur la branche (−11 %). Le gain est moindre que celui des requêtes seules ; le reste du temps est dans le calcul en Go (analyse des propriétés JSON, tris) et dans le contrôle des degrés.

## Tests, écrits avant le code

Quatre tests (`graph_health_reads_test.go`). Deux nomment les fonctions nouvelles et ne compilent pas sur `main` ; deux tiennent l'équivalence et passent sur `main`. Mutations : chaque règle du patch fait tomber un test ; trois retraits de formats de `parseStoreTime` survivent, parce que la fonction les lit par un autre chemin (repli `parseFactTime`, fraction de seconde tolérée par Go) ; `parseStoreTime` n'est pas touchée. Couverture du patch complète sauf la branche PostgreSQL de `healthTime` (section Codecov du corps). `gofmt`, `go vet` : propres ; `go test -race ./pkg/cortexdb/...` : vert (15 min) ; `go test ./...` : seul `pkg/liveview` tombe, comme sur `main`.

## Restent ouverts dans #226

Le mainteneur les a repris dans #298 (11 décembre 2026) : ouverture, `graph_health`, recherche d'ontologie par extrémité, `verify_claims`, `graph_list_all` paginé, PPR, `ShortestPathAdmitting`. Mesurée sur la même copie contre v2.183.0, réponses identiques : `graph_list_all` paginé 34,9 s → 3,3 s pour 10 pages, `verify_claims` 1,6 s → moins de 1 ms, ouverture −2,5 s ; `graph_health` et plus court chemin sans écart mesurable. Reste `predict_graph_edges` (3,3 s par appel), proposé en issue à part.
