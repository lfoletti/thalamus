# 29. `knowledge_search` garde les documents qu'un filtre de métadonnées admet

**Statut** : fusionnée le 1er décembre 2026 (#288, 422cae8), sans changement, dans v2.179.0 ; pas encore en service chez kg (v2.178.0). Envoyée en relecture le même jour (CI verte, Codecov : toutes les lignes modifiées couvertes ; branche `co-29-metadata-filter` du fork `lfoletti/cortexdb`, commit f7245ce, base `main` 593f32c, v2.178.0). **Dépend de** : rien ; s'appuie sur le périmètre des passages de #285. **Motivée par** : les profils de rappel de Thalamus (P1, `idea:thalamus:recall-profile-lens`, décision `decision:cortexdb:metadata-filter-upstream-path-2026-11-30` de kg-coding) : un profil doit restreindre un rappel à un thème ou écarter les documents remplacés sans relire les métadonnées côté gateway.

## Le manque

`knowledge_search` filtre par statut de relecture, collection ou liste de documents, pas par les métadonnées d'un document. Un client qui veut les documents d'un thème doit lire les métadonnées, puis renvoyer les identifiants. Filtrer après coup les résultats rendus réduit `top_k` et ne voit pas les passages que le classement a écartés.

## La proposition

- `plan.filters.metadata` : un petit arbre booléen sur les clés de premier niveau des métadonnées d'un document. Comparaisons `eq`, `ne`, `in`, `exists` ; combinaisons `and`, `or`, `not`. Valeurs comparées comme texte.
- Le filtre s'applique là où `knowledge_search` bâtit déjà la population des passages admis pour `document_ids` (#285) : `pprScope.loadChunks` joint `documents` et ajoute le prédicat. Toutes les voies (lexicale, vecteurs, graphe, PPR) et le remplissage de `top_k` lisent la même population.
- Le côté connaissances d'un rappel (`knowledge_memory_recall`, `build_context_pack`, `reflect`, `consolidate`) l'applique à ses passages ; les faits du graphe et les profils d'un rappel ne sont pas filtrés, comme pour `document_ids`. Les mémoires l'ignorent ; `memory_search` le vérifie et l'applique aux passages que sa marche du graphe traverse.
- La voie des médias garde seulement les passages du périmètre ; elle ignorait aussi `document_ids` sur `main`.
- `search_text`, `search_graphrag_lexical` et `SearchGraphRAG`, qui ne bâtissent pas la population, refusent le filtre au lieu de l'ignorer.
- Un filtre mal formé est une erreur, jamais une recherche sans filtre : nom hors de la liste ou d'une autre casse, `null`, liste vide. Bornes : 8 niveaux, 64 nœuds, 256 valeurs pour tout le filtre, clés `A-Z a-z 0-9 _ -` de 64 caractères au plus. Un objet vide ne contraint rien. Chaque valeur est un paramètre lié.
- `MetadataFilter` est un `map[string]any` : un type récursif fait paniquer le SDK MCP au calcul des schémas, et le serveur ne démarrait plus.
- Liste blanche des clés confinées : `plan.filters.metadata.*`.

Écarté : les comparaisons d'ordre (`lt`, `gt`), parce que SQLite et PostgreSQL n'ordonnent pas les mêmes chaînes de la même façon. Écarté aussi, sur décision du 30 novembre 2026 : un contournement dans le gateway en attendant la PR.

## Langues européennes

Sans effet : le filtre compare des valeurs de métadonnées, pas le texte.

## Preuve

Tests sur SQLite et PostgreSQL (`pkg/cortexdb/metadata_filter_test.go`), 53 mutations à la main tuées, patch couvert en entier, inventaire de 465 éléments documenté, deux tours de relecture adverse (un bloquant au premier, la voie des médias, corrigé). Notes du lot : `thalamus_local/docs/pr/co-29/`.

Taille : 291 lignes hors tests sur 12 fichiers, 6 retirées ; 569 lignes de tests.
