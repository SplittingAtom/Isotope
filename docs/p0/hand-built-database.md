# A database built by hand with CloudNativePG

What ISO-2 built before any Isotope code existed: the database version 1 will build, made with
plain manifests. Every step here is something the controller has to do. Dated 2026-12-30.

| Component | Version |
|---|---|
| Kubernetes, containerd (shared cluster) | k3s 1.35.12, containerd 2.2.10 |
| Kubernetes (local) | kind, 1.35.8 |
| CloudNativePG | 1.31.0 |
| Barman Cloud plugin | 0.16.0, with cert-manager |
| pgvector extension image | `ghcr.io/cloudnative-pg/pgvector:0.8.7-18-trixie` |
| Postgres | `ghcr.io/cloudnative-pg/postgresql:18.4-minimal-trixie` |
| Object store (in the test namespace) | RustFS 1.1.0 |

## Run it

    ./build.sh                  # needs the operator, the backup plugin and cert-manager
    ./verify.sh                 # who can connect, who cannot, TLS, archiving, backup
    ./restore.sh                # restore to a point in time
    ./expiry.sh                 # backups past retention leave the store
    ./switchover.sh             # how long a change interrupts writes, about 25 minutes
    ./extension.sh              # pgvector as a separate image, added and removed

`WITHOUT_BACKUPS=1` leaves the object store and backups out of the first two. `./teardown.sh`
removes everything.

## The steps

| # | Step | Where | Becomes |
|---|---|---|---|
| 1 | Create the project's namespace. The application's namespace carries the opt-in label. | `00-namespaces.yaml` | ISO-8, ISO-12 |
| 2 | Put the object store's keys in a Secret; create the bucket. | `build.sh`, `10-rustfs.yaml` | ISO-18 |
| 3 | Describe the store and the retention period to the backup plugin. | `20-object-store.yaml` | ISO-18 |
| 4 | Admit only the application's namespace, the pooler, the database's own instances and the operator. | `60-network-policy.yaml` | ISO-13 |
| 5 | Create the `Cluster`: image, size, memory settings, one logical database, owner role, TLS rule, archiving. | `30-cluster.yaml` | ISO-10, ISO-11 |
| 6 | Schedule a daily base backup, and take the first at once. | `30-cluster.yaml` | ISO-18 |
| 7 | Create the pooler, with TLS required. | `40-pooler.yaml` | ISO-11 |
| 8 | Create a role for one consumer, with a generated password. | `50-role.yaml` | ISO-12 |
| 9 | Combine the role's password, the pooled address and the CA certificate into one Secret in the application's namespace. | `build.sh` | ISO-12 |

## What was awkward or surprising

- **A highly available database can stay without its standby for good** (seen once in CI, in about
  forty). CloudNativePG 1.31 makes the role `streaming_replica` once, when the first server starts,
  and another part of it changes the grants of the database `postgres` at the same time. Postgres
  refuses one of the two with "tuple concurrently updated", and the role is not tried again. Isotope
  makes the role itself, in `postInitSQL`, so that nothing is left to collide.
- **TLS is not required by default.** The operator ends `pg_hba` with a rule that also accepts
  plain connections. `hostnossl all all all reject` closes it. The pooler needs its own setting,
  `client_tls_sslmode: require`.
- **The server certificate does not name the pooler.** It covers the `-rw`, `-ro` and `-r` services,
  and the pooler presents the same certificate. `verify-full` works through the pooler only once
  its names are in `certificates.serverAltDNSNames`.
- **The operator writes the password Secret only in the database's namespace**, with the user and
  the password alone. The address, CA certificate and URI, the copy into the application's
  namespace, and keeping that copy current after a rotation are all Isotope's work.
- **The network policy must admit the operator.** It reads each instance's status over the network.
  The pooler is a separate set of pods and needs a policy of its own.
- **The first backup waits for the database.** It is requested before the pod exists, reports
  `Couldn't find target pod`, and is retried every 30 seconds. That is not a failure to show anyone.
- **A role that inherits the owner owns what it creates.** Tables made by `notes_web` belong to
  `notes_web`, so another consumer cannot alter them and the role cannot be dropped while they
  exist. ISO-12 has to settle ownership before it can revoke one credential cleanly.
- **Short resource names are ambiguous.** On a cluster that also runs Cluster API, `kubectl get
  cluster` means the other kind. Use `clusters.postgresql.cnpg.io`.
- **An unreachable object store holds up a shutdown.** Postgres archives its last log segment before
  it stops. With the store gone, a deleted pod was still waiting after a minute, inside a grace
  period of 30 (`stopDelay`). A stop, resize, upgrade or delete during a store outage will do the
  same, so ISO-16, ISO-17 and ISO-21 have to check the store first or say what they wait for.
- **A role outlives its database and blocks the namespace.** With `databaseRoleReclaimPolicy: delete`
  the `DatabaseRole` has a finalizer that needs a live database. Delete the database first and the
  role never goes. ISO-17 has to delete credentials before the cluster, and a stopped database
  cannot revoke one (ISO-12).
- **Schedules have six fields**, seconds first.
- **Resize in place is not the default**: `resourcesUpdateStrategy` is `recreate` unless set.
- **Retention is counted in whole days**, so expiry cannot be tested by waiting.
  `expiry.sh` makes backups look old by editing their `backup.info`.
- **Expiry runs on a timer, not after a backup**: when the pod starts, and every 30 minutes after
  that by default. A failed run is retried after 5 minutes.
- **Expiry goes by the order of backup ids.** Once Barman finds the newest backup older than the
  window, it removes every one with an earlier id.

## Extensions as separate images (ISO-3)

`extension.sh` passes on the shared cluster with the versions above. Adding and removing the image
keeps the Postgres image, the volume, the system identifier and the data (property S1).

- **Every change of the extension list restarts Postgres.** The pod is replaced, because its
  volumes change. On one instance that took 11 to 21 seconds, and once 78; ISO-4 measures the
  interruption for a pair.
- **Nothing stops somebody from removing an image that is in use.** Postgres starts, other tables
  work, and reading a vector column fails with "could not access file". Putting the image back
  repairs it. ISO-14 has to refuse to disable an extension that something in the database uses.
- **The image only puts files in place.** `CREATE EXTENSION` is a separate step, by a superuser,
  and Isotope has to do it: the owner role cannot.

## How long a change interrupts writes (ISO-4)

`switchover.sh` measured this on the shared cluster on 2026-12-30: a primary and one replica on
different nodes, with backups on, and four writers going through the pooler. Each figure is the
longest that any one writer went without a commit, over five rounds. An ordinary write took 62 ms.

| Change | Shortest | Longest |
|---|---|---|
| Minor version, 18.3 to 18.4 and back | 7.4 s | 9.5 s |
| Compute preset: memory and the settings that follow it | 7.2 s | 9.5 s |
| CPU alone, resized in place | 0.1 s | 0.3 s |
| Primary's pod deleted | 6.4 s | 7.5 s |

**The 10-second target of S2 holds**, with half a second to spare in the worst round.

- **It holds only with two pooler settings.** With PgBouncer's defaults the same changes took 15 to
  32 seconds: it waits 15 seconds for an answer from the pod that is gone
  (`server_connect_timeout`), and 15 more before it tries again (`server_login_retry`). They are 2
  and 1 in `40-pooler.yaml`, and Isotope sets them on every pooler.
- **The figure includes the client's own patience.** The writers give up on a statement after 3
  seconds and connect again. A client with a longer timeout can wait longer.
- **A new image and new Postgres settings cannot go in one change.** The operator refuses it, so
  ISO-16 and ISO-21 have to make them one after the other.
- **A pod that has just started is refused for a moment**, until the network policy knows its
  address. An application has to try again when it starts.

## Growing the storage of a running database (ISO-16)

`growth.sh` grew a pair from 1Gi to 2Gi on the shared cluster's default storage on 2026-12-30, in a
namespace that it deletes again. Both volumes reported their new size after 63 seconds, and the file
system in each had grown with them. Neither server restarted, and a writer went without a commit for
at most 0.9 seconds.

The operator asks for the larger volumes and then says that all is well, also while they are not
there or when the storage class cannot enlarge a volume at all. Isotope compares the volumes itself.

## Backups with RustFS (ISO-5)

`build.sh`, `verify.sh`, `restore.sh` and `expiry.sh` together prove an object store: continuous
archiving, a base backup, a restore to a point in time as a new cluster, and expiry. All pass on the
shared cluster against RustFS 1.1.0; the restore took 64 seconds. Only `10-rustfs.yaml` and
`20-object-store.yaml` name the store, so the same scripts can test another one (ISO-20).

| Setting | AWS S3 | RustFS |
|---|---|---|
| `endpointURL` | left out | the service's address |
| Anything else | | nothing: no checksum, signature or path-style setting |

AWS S3 itself was not tested here; that needs a bucket and keys.

## For later tickets

- **A named backup has no protection from expiry (ISO-18).** The plugin has one retention period
  per `ObjectStore` and documents no way to keep a single backup, while R-BKP-5 says a named backup is kept
  until deleted. Named backups need a store path of their own.
- **The plugin's record of the recoverable window can fall behind (ISO-18).** When something else
  changed the `ObjectStore` first, the update is skipped (plugin issue 758). Do not take that
  status as the only source for the window shown to people.
- **Reported upstream, not seen here.** Credentials inside an `endpointURL` are logged in clear text
  (issue 1143), so ISO-18 must refuse such an address. The sidecar can slow the primary pod's
  termination to minutes (issue 1039), which ISO-4 has to measure with backups on. Expiry ignores
  archives left under an earlier server name (issue 1253), which matters after a major upgrade
  (ISO-35).
