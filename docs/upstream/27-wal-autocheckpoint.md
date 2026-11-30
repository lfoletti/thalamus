# 27. Le point de contrôle automatique du WAL devient un réglage

**Statut** : fusionnée le 29 novembre 2026 (#279, d0b4acfc2), dans v2.176.0. Branche `co-45-wal-autocheckpoint` du fork lfoletti/cortexdb (tête 8cd906b), base `main` 8b46456 (v2.175.0). **Taille** : 80 lignes hors tests, 246 lignes de tests. **Dépend de** : rien. **Motivée par** : le passage du serveur de kg (ai-engineering, 28 novembre 2026), où 200 appels de `delete_document_graph` ont pris 978 s.

## Le défaut

Le moteur ouvre SQLite en WAL sans régler `wal_autocheckpoint`. Le défaut de SQLite (1 000 pages, 4 Mo) s'applique : la validation qui fait passer le journal au-delà de ce seuil le replie dans la base et synchronise le fichier. Un `delete_document_graph` écrit environ 24 Mo, donc un point de contrôle part presque à chaque effacement, en plus du `wal_checkpoint(TRUNCATE)` que le moteur lance déjà toutes les 30 secondes (`pkg/core/store_checkpoint.go`).

Sous Linux une synchronisation atteint le disque (3,4 ms pour 4 Ko au serveur : KVM, ext4). Sous macOS elle ne l'atteint pas sans `F_FULLFSYNC` (0,03 ms au Mac mini). Le coût ne se voit donc pas sur un Mac.

## La correction

- `core.ResourceConfig.WALAutoCheckpointPages` : 0 garde le défaut de SQLite, une valeur positive pose ce seuil, une valeur négative coupe le point de contrôle automatique, une valeur au-delà de 2 147 483 647 s'écrit 2 147 483 647 (SQLite lit le seuil sur 32 bits et prend un nombre plus grand pour « coupé »). La valeur passe par la chaîne d'ouverture, donc sur chaque connexion du pool.
- `cortexdb-grpc` lit `CORTEXDB_WAL_AUTOCHECKPOINT` : un nombre de pages de 1 à 2 147 483 647, ou `off`. Le journal de démarrage nomme le réglage. Toute autre valeur est refusée avant l'ouverture, comme un `CORTEXDB_VECTOR_INDEX` inconnu ; la variable est refusée sur PostgreSQL.
- Une ligne dans `docs/GUIDE.md`, qui dit le prix de `off` : le journal tient une période d'écritures, et une coupure de courant peut perdre les validations de cette période.

Sans réglage, rien ne change.

## Mesures (v2.175.0, copie du cerveau servi d'ai-engineering : 249 552 nœuds, 2,8 Go)

| | défaut | `off` | 20 000 pages |
| :- | :- | :- | :- |
| 20 effacements, serveur | 36,9 s | 8,4 s | 20,6 s |
| octets écrits pendant ces effacements | 484 Mo | 212 Mo | |
| cycle de 40 documents (ouverture, effacement, versement, fermeture), serveur | 99 s | 72 s | |
| 20 effacements, Mac mini | 5,1 s | 3,9 s | |

`quick_check` : ok après les deux cycles. Avec `off`, un versement sur quarante a pris 11,6 s derrière le point de contrôle périodique.

## Tests, écrits avant le code

Sept tests, qui ne compilent pas sans le code. Dix-sept mutations à la main, chacune prise par un test (`thalamus_local/docs/pr/lot_ecriture/failing_first.md`). `make precommit` : vert, aucun bloc du patch sans test. Relecture adverse du 29 novembre : aucun bloquant, dix points, huit corrigés et deux nommés dans le corps (`adversarial_review_r1.md`). Suite entière avec détection de courses : seuls tombent `pkg/liveview` (`TestHashedAssetsAreImmutableTypedAndCompressedOnce`) et quatre tests d'`internal/cli` sous la variable `CORTEXDB_MEMORY_SEMANTIC_FLOOR` du canari, qui tombent aussi sur `main` 8b46456 ; `internal/cli` est vert sans cette variable. Évaluation lexicale : verte. `gremlins` n'a pas tourné : il s'arrête sur l'échec de `pkg/liveview`. L'inventaire des classes n'a pas été lancé : la PR ne touche aucun outil, lecture ni écriture du moteur. Bancs de bout en bout : non lancés.

## Ce que kg fait ensuite

Après la fusion et une version du moteur : `CORTEXDB_WAL_AUTOCHECKPOINT=off` dans l'unité du serveur gRPC, et le même réglage pour les passages de newskit qui ouvrent le cerveau en processus. Reste ouvert, hors de cette fiche : le volume écrit par effacement (24 Mo, fusion des segments FTS5).
