# 31. `expand_graph` départage les voisins à égalité de score par leur support

**Statut** : fusionnée le 16 décembre 2026 (liliang-cn/cortexdb#307, a0a0c72f), après v2.185.0. Branche `co-50-neighbor-support` du fork (tête 40374746), base `main` 1e9248a5 (v2.185.0). **Taille** : 134 lignes hors tests (dont la documentation), 785 lignes de tests. **Dépend de** : rien. **Motivée par** : le chantier C8 de Thalamus, point (1) : `th_entity` et `th_expand_graph` sur ai-governance rendaient, sous un `limit`, les premiers voisins par ordre alphabétique.

## Le constat

Sur un graphe où l'extracteur écrit une relation par document qui l'énonce, un voisin cité par beaucoup de documents est atteint par beaucoup d'arêtes parallèles. `WeightedNeighbors` ne garde que le meilleur chemin vers chaque nœud : avec des poids uniformes, tous les voisins à un pas valent 0,5, l'égalité se tranche par l'identifiant, et `expand_graph` avec `relation_policies` et un `limit` garde les premiers dans l'ordre alphabétique.

## La correction

- `ScoredNeighbor.Support` : le nombre d'arêtes comptées qui donnent au nœud son meilleur score, à la profondeur où il l'obtient. Égalité de poids à l'arrondi près (`sameWeight`, relatif 1e-12).
- Ordre : score, puis distance, puis support, puis identifiant. Les scores ne changent pas.
- `TraversalOptions.Count` : le filtre des arêtes que le support compte, demandé une fois par nœud. Une arête ne compte que sur un chemin compté depuis le départ.
- `expand_graph` passe le filtre de sa réponse (`servedEdges` : expiration, prémisses sous la portée) et rend `support` à côté de `scores`. Une arête qu'un seul document expiré énonce ne compte pas, ni ce qui est derrière elle.

## Mesures

Copie d'ai-governance (`gov41.db`), `expand_graph` sur `entity:ai_act` : `limit` 15, 10 à 11 ms sur `main`, 34 à 43 ms sur la branche (437 arêtes au lieu de 17, la marche n'est plus coupée au premier trouvé) ; `limit` 2000, mêmes nœuds des deux côtés, 128 ms contre 130 à 135 ms. Ordre servi : high_risk_ai_system (28), ai_office (20), requirements_for_high_risk_ai_systems (12), safety_component (10), gdpr (9).

## Vérification

Tests écrits avant le code. 31 mutations, 31 tuées. Trois relectures adverses (r1 : arêtes de documents expirés comptées, corrigé ; r2 : seule la dernière arête d'un chemin vérifiée, corrigé ; r3 : sans bloquant). Couverture du patch complète. `-race` des paquets touchés : vert. Suite complète : seuls `pkg/liveview` (rouge aussi sur `main`) et un test de la CLI qui lit la variable canari échouent. Dossier : `thalamus_local/docs/pr/co-50/`.

## Reste

Le point (3) de C8 (type et propriétés des nœuds vidés pour une clé restreinte) est posé à l'amont dans l'issue #306 ; fiche 32. Côté Thalamus, `th_entity` lira `support` une fois la PR fusionnée.
