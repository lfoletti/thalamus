# 28. Sous l'index binaire, une réparation de dimension est refusée

**Statut** : fusionnée le 30 novembre 2026 (#284, df9c612), dans v2.177.1 ; en service chez kg en v2.178.0 depuis le 30 novembre. Défaut reproduit et correction envoyée le 29 novembre 2026 (CI verte, Codecov : 100 % du diff ; branche `co-48-binary-repair`, commit 0dca5ce, base `main` aedb3b9, v2.177.0). **Dépend de** : rien. **Motivée par** : le témoin du serveur de kg, rouge dès que `CORTEXDB_VECTOR_INDEX=binary` a été posé dans les unités (29 novembre 2026).

## Le défaut

Un magasin rempli sans encodeur porte des vecteurs d'attente d'une autre largeur (64 dimensions chez kg). Rouvert avec l'encodeur, `vector_dimension_repair` doit les réécrire à la largeur de l'encodeur. Sous l'index HNSW il le fait. Sous l'index binaire il échoue pour chaque lot :

```
write batch at 0: vectorstore: upsert_batch: invalid embedding at index 0:
vector dimension mismatch: got 8, expected 32
```

## La cause, lue dans le code

- `initBinaryIndex` (`pkg/core/store_binary.go`, lignes 41 à 45) : quand la dimension du magasin est laissée à la détection (`VectorDim == 0`), il lit la largeur du premier vecteur stocké et l'écrit dans `s.config.VectorDim`.
- `UpsertBatch` (`pkg/core/store_crud.go`) valide chaque vecteur contre `s.config.VectorDim`. Les vecteurs de l'encodeur sont donc refusés : le magasin se croit de la largeur des vecteurs d'attente.
- Sous HNSW sans quantification, l'ouverture ne fixe pas `VectorDim` ; la réparation passe.

Essai fait : en gardant la largeur détectée dans une variable locale au lieu de `s.config.VectorDim`, le test de reproduction passe.

Cet essai ne suffit pas comme correction : l'index binaire reste créé à l'ancienne largeur, et `binaryAdd` ignore tout vecteur d'une autre largeur. Les vecteurs réparés seraient écrits mais absents de l'index jusqu'à la réouverture. La correction doit aussi reconstruire l'index à la largeur de l'encodeur.

Non vérifié : le commentaire d'`initBinaryIndex` dit suivre le HNSW quantifié ; le même défaut y est possible.

## Reproduction

`TestARepairRewritesPlaceholderVectorsUnderEachIndex` (`pkg/cortexdb/reembed_binary_repro_test.go`) : deux lignes de 32 dimensions, réouverture avec un encodeur de 8 dimensions, réparation. Le cas `hnsw` passe, le cas `binary` échoue avec le message ci-dessus.

```
go test ./pkg/cortexdb -count=1 \
  -run TestARepairRewritesPlaceholderVectorsUnderEachIndex
```

## Langues européennes

Sans effet : le défaut ne dépend pas du texte.

## Ce que kg faisait en attendant

newskit 1d2fd9c (29 novembre) : le moteur d'une construction complète de cerveau est lancé sans `CORTEXDB_VECTOR_INDEX` ni `CORTEXDB_BINARY_OVERSAMPLE` (`cerveau_cortexdb.Serveur`). Le cerveau servi garde l'index binaire : ses passages encodent à l'écriture et n'appellent pas la réparation sur des vecteurs d'attente. Contournement retiré le 30 novembre 2026 (newskit a6b57f8, en 0.1.90) : la construction suit l'index des vecteurs du serveur ; le témoin du serveur, qui construit un cerveau sous `CORTEXDB_VECTOR_INDEX=binary`, est vert en v2.178.0 (72 tests).

## La correction envoyée (#284)

- `initBinaryIndex` garde pour l'index la largeur lue dans la table ; `Config.VectorDim` reste à 0 à l'ouverture, comme sous HNSW sans quantification.
- `binaryAdd` retire de l'index le code d'une ligne réécrite à une autre largeur.
- L'index garde sa largeur jusqu'à la réouverture, où il se refait depuis la table. D'ici là, la recherche à la nouvelle largeur balaie la table.

Écarté après la relecture adverse du 29 novembre : le déplacement de l'index vers la nouvelle largeur sans réouverture. Une reconstruction qui échouait laissait un index vide auquel la recherche se fiait (1 ligne rendue sur 5), et le compte d'écritures qui décidait du déplacement pouvait contredire la table.

Changements visibles pour un appelant, nommés dans le corps : `Config().VectorDim` et `Stats().Dimensions` valent 0 jusqu'à la première écriture d'un magasin binaire rouvert ; la première écriture fixe la dimension ; une requête d'une largeur que l'index ne porte pas balaie la table au lieu d'être refusée.

Preuve : 4 tests rouges sur `main` avec le message du défaut, 1 test de garde, 5 mutations à la main tuées, patch couvert en entier. Notes du lot : `thalamus_local/docs/pr/lot_binaire/`.

Fusionnée le 30 novembre 2026 ; contournement de newskit retiré le même jour (a6b57f8).
