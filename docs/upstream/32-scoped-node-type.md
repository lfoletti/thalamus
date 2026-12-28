# 32. Sous une portée, une entité est servie avec le type que lui a donné une collection permise

**Statut** : fusionnée le 19 décembre 2026 (liliang-cn/cortexdb#309, 33d563cc), publiée dans v2.186.0 (CI verte, Codecov 96,3 % : 4 lignes partielles déjà partielles sur `main`, déclarées). Branche `co-51-scoped-node-type` du fork (tête 46c57bab), base `main` d1add2f5 (v2.185.0 et #308). **Taille** : 232 lignes hors tests ajoutées, 74 retirées ; 637 lignes de tests ; 16 fichiers. **Dépend de** : rien. **Motivée par** : le point (3) du chantier C8 de Thalamus, posé à l'amont dans l'issue #306. Sous une clé restreinte, `th_entity` et `th_expand_graph` rendaient des entités sans type, et un filtre `node_types` ne trouvait rien.

## Le constat

Sous une règle de connaissance, `scopedNode` sert une entité en copie réduite : identifiant et nom, `node_type` vide. Le type stocké est celui du dernier écrivain, quelle que soit sa collection. L'issue #306 proposait de servir l'entité entière quand toutes ses collections sont permises. Le mainteneur a refusé (16 décembre 2026), pour deux raisons. Une mémoire ou `upsert_entities` sans morceau stocké réécrivent le type sans toucher `collections`. Et une écriture de beta ne doit pas changer la réponse servie à alpha (`before == after`). Il a proposé la voie retenue ici : un type par collection, choisi parmi les collections permises.

## La correction

- `collection_types` sur le nœud de l'entité : collection → type donné par la dernière écriture de cette collection. Le registre est tenu par les écritures qui tiennent `collections` (`mergeEntityCollections`, `mergeMentionCollections`) et part toujours du registre stocké. Une métadonnée de l'appelant sous ce nom ne le remplace pas. Une écriture qui ne liste aucune collection le laisse tel quel : mémoire, `upsert_entities` sans morceau, entrée sous un alias. Un type générique `entity` ne remplace pas un type déclaré.
- Le registre prend le type que l'écriture a donné. L'extraction de `knowledge_save` et de l'ingestion média type chaque entité « entity », puis `preserveDeclaredEntityTypes` y remet le type déclaré stocké, peut-être celui d'une autre collection. La préservation rend désormais les nœuds qu'elle a retypés (`writtenTypes`), et le registre les lit. Ce défaut a été trouvé par la relecture adverse r1.
- `scopedNode` sert `permittedType` : parmi les collections permises, par ordre de nom, le premier type déclaré, sinon `entity`, sinon rien.
- Les filtres par type lus sous une portée prennent le type servi (`servedTypeOf`) : `graph.TraversalOptions.TypeOf` pour `expand_graph` et `knowledge_memory_neighbors`, et plus de pré-filtre par type stocké dans `find_nodes`. `ofTypes`, devenu sans effet, est retiré.
- La frontière d'`expand_graph` juge le nœud tel qu'il est servi (`servedNodeOf`), pour `stop_node_types`, `exclude_node_types`, `property_equals` et `require_properties`. Sur `main`, sous une portée, elle lisait le nœud stocké. Une écriture de beta changeait l'endroit où la marche d'alpha s'arrêtait. Et `property_equals` sur la description disait à alpha si une description de beta qu'il devinait était la bonne (sonde du 17 décembre 2026). Cet oracle est fermé par la PR.

## Écarts avec main

Une entité écrite avant le changement n'a pas de registre. Elle est servie sans type, comme aujourd'hui, jusqu'à ce qu'une collection l'écrive de nouveau. Il n'y a pas de rattrapage : le magasin ne sait pas quelle collection a écrit le type actuel. Sans portée, l'entité porte une propriété de plus (`collection_types`).

## Vérification

Tests écrits avant le code. Avec les tests de la tête posés sur `main`, 12 des 13 tests de comportement tombent ; le treizième tient ce que fait déjà `main`. 35 mutations à la main, 35 tuées. Couverture du patch complète. Scénarios différentiels (`make diffmain`) : chaque écart est voulu et nommé dans le corps. Relecture adverse r1 : 1 bloquant (le type préservé), 4 remarques, 6 détails, tous corrigés ou nommés. Relecture r2 : aucun bloquant ; le plan avec embedder et l'ingestion média n'avaient pas de test (deux mutants survivants), ajouté. Dossier : `thalamus_local/docs/pr/co-51/`.

## Reste

- Une mémoire ou `upsert_entities` sans morceau stocké peuvent remplacer la liste `collections` par une chaîne venue des métadonnées. L'entité disparaît alors de toute portée. C'est un écart préexistant, trouvé par la relecture r1 et hors de cette PR. Posé à l'amont dans l'issue #310 le 17 décembre 2026.
- Côté Thalamus, `th_entity` et `th_expand_graph` serviront le type sous une clé restreinte dès la fusion, sans changement du gateway.
