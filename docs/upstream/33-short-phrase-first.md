# 33. Un nom de deux ou trois mots est servi par les passages qui le tiennent

**Statut** : en relecture depuis le 28 décembre 2026 (liliang-cn/cortexdb#340, ouverte en brouillon le même jour). Branche `co-53-short-query-terms-first` du fork (tête 061f756e), base `main` 01e93e84 (v2.190.0 et deux commits). **Taille** : 89 lignes hors tests, 294 lignes de tests. **Dépend de** : rien. **Motivée par** : la recherche de governance.news, où « vinh » rendait cinq passages sur Vinh Nguyen et « vinh nguyen » deux.

## Le constat

`searchKnowledgeHybrid` place d'abord les passages qui contiennent un mot seul (`isBareKeyword`, `keywordFirstChunks`). Une question de deux mots n'est pas un mot seul : elle est fondue par score comme une phrase, et la recherche par vecteurs, qui ne sait rien d'un nom, passe devant les passages qui le portent. Sur ai-governance (28 000 documents, v2.185.0), cinq premiers passages : `vinh` 5 sur 5, `vinh nguyen` 2 sur 5, `"vinh nguyen"` 2 sur 5, `vinh-nguyen` (un seul champ) 5 sur 5. Sur `main`, le test de la PR rend 0 sur 5.

## La correction

- `shortPhraseQuery` : deux ou trois termes nus, ou un à trois termes entre guillemets droits.
- `phraseFirstChunks` : les candidats qui tiennent la suite de mots (côte à côte, dans l'ordre, mots entiers, sans casse ni accents) passent devant, quelle que soit la liste qui les a trouvés ; les deux groupes gardent l'ordre de la fusion ; les scores suivent la place.
- Aucun candidat ne tient la suite : la fusion par score reste telle quelle, scores compris.

Deux versions écartées en relecture adverse : les mots épars promus (« late filing fines » faisait passer un mémo hors sujet), puis les passages promus rangés par le seul rang lexical (« risk management » faisait passer des mentions devant les documents de fond).

## Limites dites dans le corps

Seuls les candidats des deux listes bougent : sur un grand cerveau où les deux mots sont fréquents séparément, la liste lexicale peut ne tenir aucun passage au nom entier, et la réponse reste celle de `main`. Pas de mesure après le changement sur ai-governance : elle se fera à la montée de la version qui portera la PR. Les passages trouvés par `keywords` ou `alternate_queries` ne sont pas promus. La ponctuation ne sépare pas deux mots.

## Vérification

Tests écrits avant le code. 25 mutations à la main, 25 tuées. Deux relectures adverses (r1 : un bloquant, règle resserrée ; r2 : un bloquant plus étroit, remède du relecteur appliqué). Couverture du patch complète en local. `-race` du paquet touché : vert. Niveau 3 laissé à la CI de l'amont (ni accès, ni écriture, ni contrat public).

## Reste

Après fusion et montée de version : recompter les quatre questions sur ai-governance. Côté Thalamus, rien à changer : `askBrain` appelle `knowledge_search` en mode `graph`, qui passe par ce chemin.
