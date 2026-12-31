---
title: "Isotope v1: self-hosted Postgres control plane"
date: 2026-12-26
product: Isotope
status: final
finalized: 2026-12-29
hadron: {project: isotope, spec: ISO-S1, tickets: ISO-1 to ISO-51}
owner: Chris
author: Claude, for Chris
target: 2027-09-30
sources:
  - "ProductDiscovery/Isotope/Competitive.md and ResearchBrief.md, research of 2026-12-26"
  - "Design session with Chris, 2026-12-26: 32 decisions and 6 follow-ups (section 12)"
  - "Identity decision by Chris, 2026-12-27: Catalyst is the only identity source in version 1"
  - "No-terminal decision by Chris, 2026-12-29: everything is done through the console or the MCP server"
  - "Ease-of-use decisions by Chris, 2026-12-29: no approvals in version 1 (decisions 50 to 55)"
  - "Sign-in decision by Chris, 2026-12-30: Isotope is an OAuth client of Catalyst, and its administrators are one Catalyst group (decisions 56 and 57)"
  - "Finalized at Chris's request, 2026-12-29; filed in the Hadron project isotope (tickets ISO-n)"
  - "P0 gate approved by Chris, 2026-12-31, with changes to S1, S2 and R-CONN-6, and R-LIFE-6 added"
  - "P1 gate approved by Chris, 2026-12-31, with a change to S2: 95 of 100 changes within 10 seconds"
  - "Product/Vision.md, Isotope section and principles, as updated 2026-12-26"
  - repo: SplittingAtom/CatalystPlatform
    commit: 44236937
---

> Copy of `Product/Isotope/Spec - Isotope v1.md` in the factory vault, taken 2026-12-31. The vault file wins:
> if the two differ, follow the vault and refresh this copy. Vault links (`[[...]]`) do not resolve here.

# Isotope v1: self-hosted Postgres control plane

Isotope is the platform's database product: a control plane, installed into a customer's
Kubernetes cluster, through which people and agents provision Postgres databases and which then
owns their lifecycle. This spec covers version 1. It turns the decisions of 2026-12-26 into
requirements; the research behind them is in
[[ProductDiscovery/Isotope/ResearchBrief|the research brief]] and
[[ProductDiscovery/Isotope/Competitive|the competitive research]], and the direction it
follows is in [[Product/Vision|the Vision]].

No code exists. Nothing here has been built or tested, and section 10 lists what is assumed.
The work is tracked in the Hadron project `isotope`: this spec is ISO-S1, and its tickets are
ISO-1 to ISO-6 (P0), ISO-7 to ISO-27 (P1) and ISO-28 to ISO-51 (P2).

## 1. Goals

1. A person or an agent can go from "I need a database" to a running, backed-up Postgres with
   a connection delivered to an application, without Kubernetes access and without anyone
   handling a password.
2. Everything a user needs to manage that database afterwards is in the product: credentials,
   extensions, parameters, scaling, backup and restore, upgrades, metrics, logs, stop and
   start, and deletion.
3. Two flavors, Standard and Vector (pgvector), on one upstream Postgres run by CloudNativePG.
4. Compute is separated from storage in the four ways version 1 commits to (section 2).
5. Agents use Isotope through an MCP server under the rights of the person they act for.
   Version 1 holds no action for approval; every action is audited (decision 50).
6. A second organization can install it from one Helm chart.
7. Once Isotope is installed, nobody needs a terminal. Everything a user or an administrator
   does is available in the console, and everything a user does is available to their agent
   through the MCP server. `kubectl` and the CLI are never the only way to do something.

## 2. The compute and storage requirement

The owner's mandatory requirement, as decided on 2026-12-26.

| # | Property | Release |
|---|---|---|
| S1 | Postgres, each extension and the data are independent pieces: any one can be replaced without rebuilding the others. Replacing an extension restarts Postgres. | Version 1 |
| S2 | Compute can be destroyed and recreated on the same data without copying it. Minor upgrades and compute resizes interrupt a Highly available database for at most 10 seconds in at least 95 of 100 changes, and never for more than 30, measured through the pooled endpoint with a client that gives up on a statement after 3 seconds. | Version 1 |
| S3 | Compute and storage are sized, scaled and charged against quota independently. | Version 1 |
| S4 | Clients use stable endpoints that do not change across upgrades, failover, resize or stop and start. | Version 1 |
| S5 | A major upgrade interrupts writes for under 60 seconds and can be rolled back. | After version 1 |

The 10-second figure is a target taken from what CloudNativePG reports. It is measured on the
atom cluster in phase P0 and becomes a commitment only then.

Measured there on 2026-12-30 (ISO-4), as the longest any of four writers went without a commit, over
five rounds: 9.5 seconds for a minor upgrade and for a compute resize, 7.5 seconds after the
primary's pod was deleted.

## 3. Architecture

```mermaid
flowchart LR
  subgraph clients["Clients"]
    console["Console<br/>(TypeScript, React)"]
    cli["CLI"]
    agent["Agents<br/>(Kaiju, external)"]
    gitops["Administrator<br/>GitOps"]
  end

  subgraph isotope["Namespace isotope-system"]
    api["API server (Go)<br/>roles, quotas, audit"]
    mcp["MCP server (Go)"]
    ctrl["Controller and<br/>admission check (Go)"]
    hist[("History database<br/>audit, operations")]
  end

  subgraph k8s["Kubernetes API"]
    crs["Isotope resources<br/>Project, Database, Credential,<br/>Backup, Restore, Operation"]
  end

  subgraph proj["Namespace per project"]
    cnpg["CloudNativePG cluster<br/>per database"]
    pool["PgBouncer pooler"]
  end

  idp["Catalyst<br/>users, groups, sign-in"]
  s3[("S3-compatible store")]
  prom["Cluster Prometheus"]
  app["Application namespace<br/>(for example a Foundry app)"]

  console --> api
  cli --> api
  agent --> mcp --> api
  api --> crs
  gitops --> crs
  ctrl --- crs
  ctrl --> cnpg
  ctrl --> pool
  ctrl -->|"writes Secret"| app
  api --> hist
  api -.-> idp
  api --> prom
  cnpg --> s3
  prom -.-> cnpg
  app --> pool --> cnpg
```

| Component | What it does |
|---|---|
| **Controller** | Watches Isotope resources and creates and updates CloudNativePG resources, poolers, network policies, Secrets and monitoring objects. Runs scheduled work (maintenance windows, backup expiry). Includes the admission check that validates every write to an Isotope resource and enforces quotas. |
| **API server** | The only writer of Isotope resources on behalf of users and agents. Authenticates callers, checks roles and quotas, records operations and audit entries, and serves metrics, logs and query statistics to the console. |
| **MCP server** | Exposes the API to agents as MCP tools, including governed SQL execution. Holds no logic of its own beyond tool definitions and the SQL path. |
| **Console** | Web application for users and administrators. A client of the API server. |
| **CLI** (`isoctl`) | Command-line client of the API server. |
| **History database** | A small Postgres holding audit entries and finished operations. A plain CloudNativePG cluster created by the chart, not an Isotope `Database`. |
| **CloudNativePG** | Runs every Postgres cluster. Bundled at a pinned version. |

**Databases outlive the control plane.** If any Isotope component is down, existing databases
keep serving, failing over and backing up. Creating, changing, issuing credentials and scheduled
minor upgrades stop until it returns.

**One cluster.** An installation manages databases in the cluster it runs in and no other.

## 4. Requirements

Requirement ids are stable; tickets refer to them.

### 4.1 Resource model (R-MODEL)

Isotope's resources are the source of truth for desired state. They live in the API group
`isotope.splittingatom.io`.

| Kind | Scope | Purpose |
|---|---|---|
| `Project` | Cluster | A tenant. Creates and owns one namespace; carries members, quota and a default maintenance window. |
| `Database` | Project namespace | One Postgres database: flavor, version, compute preset, storage, shape, extensions, parameters, backup retention, maintenance window, exposure, protection, run state. |
| `Credential` | Project namespace | A named grant on one database for one consumer: access level, target namespace, rotation. |
| `Backup` | Project namespace | An on-demand, named backup of a database. |
| `Restore` | Project namespace | A request to create a new database from a backup or a point in time. |
| `Operation` | Project namespace | One tracked action on a database, with status, steps and requester. Short-lived; copied to the history database when finished. |
| `PostgresCatalog` | Cluster | Administrator-published major and minor versions and extension images, with the allowed list. |
| `ComputePreset` | Cluster | A named compute size with its Postgres memory settings and connection limits. |
| `ObjectStore` | Cluster | A registered S3-compatible store with its credentials Secret. |
| `ParameterPolicy` | Cluster | The allowlist of tunable Postgres parameters with ranges and restart flags. |

- **R-MODEL-1.** `Database` has an `engine` field. Version 1 accepts only `postgres`.
  Engine-neutral fields (project, preset, storage, shape, backups, exposure, protection, run
  state) are kept apart from a `postgres` section (version, extensions, parameters).
- **R-MODEL-2.** Each `Database` maps to exactly one CloudNativePG `Cluster`. Isotope's
  `Database` kind is distinct from CloudNativePG's own `Database` kind, which Isotope uses
  internally for the logical database.
- **R-MODEL-3.** The admission check rejects any create or update, from any writer, that fails
  validation or exceeds quota. Users and agents have no Kubernetes permissions on these
  resources; platform administrators do.
- **R-MODEL-4.** Status on every resource reports phase, conditions and the last operation, in
  a form the console and `kubectl` both read.

An illustration of the intended shape, not a final schema:

```yaml
apiVersion: isotope.splittingatom.io/v1alpha1
kind: Database
metadata:
  name: notes
  namespace: iso-team-apps
spec:
  engine: postgres
  flavor: vector          # standard | vector
  preset: small           # small | medium | large
  storage: 10Gi
  shape: single           # single | highly-available
  readReplicas: 0
  state: running          # running | stopped
  deletionProtection: false
  backup:
    retentionDays: 7
  maintenanceWindow: {day: sunday, startUTC: "02:00"}
  exposure:
    external: false
  postgres:
    version: "18"
    extensions: [vector]
    parameters:
      statement_timeout: "30s"
```

### 4.2 Projects, roles and quotas (R-GOV)

- **R-GOV-1.** Catalyst is the only identity source in version 1. Isotope has no users,
  passwords or login page of its own.
  - **Sign-in.** Isotope is a registered OAuth client of Catalyst's authorization server
    (authorization code with PKCE), as Hadron is. The person signs in on Catalyst's own page
    and returns to Isotope's registered address. Whatever Catalyst offers (password, Entra
    single sign-on) works unchanged. (Decision 56.)
  - **Every request.** The API server validates the caller's credential with Catalyst's
    `POST /auth/introspect` (contract version 1) and takes the person and their groups from
    the answer. For a sign-in token it names its own address as the `resource`. Answers are cached for a short time, and an unknown contract version or an
    unreachable Catalyst denies.
  - **Accepted credentials.** A Catalyst sign-in token issued for Isotope's address, or a
    Catalyst personal API key. Both name a person. Catalyst service-account keys are refused, because they name no person.
  - **Break-glass.** Catalyst's setup super admin is the way back in: they sign in to Catalyst and
    add somebody, or themselves, to "Isotope Administrators". Isotope adds no local account.
  - **Seam.** Identity sits behind one internal interface with Catalyst as its only
    implementation, so that direct OIDC can be added later without touching the rest.
- **R-GOV-2.** Four fixed roles, driven by Catalyst groups. Platform administrator is held by
  members of the Catalyst group "Isotope Administrators" and nobody else: a Catalyst super
  admin has to be in the group too (decision 57). For
  the other three, a project owner binds any Catalyst group to a role in their project; a
  person's role in a project is the highest among their groups. Members are added and removed
  in Catalyst's user management, or by an Entra app-role mapping there. Catalyst seeds the
  groups "Isotope Administrators", "Isotope Owners", "Isotope Members" and "Isotope
  Viewers", and a new installation binds the last three to a default project so that a proof
  of concept works at once.

  | Role | Scope | Can |
  |---|---|---|
  | Platform administrator | Installation | Manage catalogs, presets, object stores, parameter policy, quotas and projects; see everything; issue break-glass superuser credentials. |
  | Project owner | Project | Manage members; create, change and delete any database in the project. |
  | Project member | Project | Create databases within quota; manage databases they created, including deleting them, switching on external access and starting a major upgrade; issue credentials; back up; restore. |
  | Project viewer | Project | See status, metrics, logs and history. Cannot connect or change anything. |

- **R-GOV-3.** An agent acts with a credential that names a person (a Catalyst personal API
  key, or an Isotope access token under R-API-2) and has that person's role and never more.
  Deactivating a person in Catalyst ends their access to Isotope within the cache period.
- **R-GOV-4.** Each project has a quota for total CPU, total memory, total storage and number
  of databases, with an installation default. Every instance of a database counts, including
  replicas. Stopped databases count for storage only. Quota is checked on create, resize,
  replica change, storage growth and start, and mirrored into a Kubernetes `ResourceQuota` on
  the namespace. A refused request states the requested and available amounts.
- **R-GOV-5.** Backup storage used per project is reported and not capped.

### 4.3 Confirmation in place of approval (R-APPR)

Version 1 has no approval step (decision 50, 2026-12-29): ease of use comes first, and what a
role allows runs at once. This departs from the Vision's fifth principle for version 1, and
the Vision records the exception. Approvals are a later release (section 8).

- **R-APPR-1.** No action is held for another person, and no agent action is held for the
  person the agent acts for. A request that role and quota allow starts immediately, from the
  console, the API and the MCP server alike.
- **R-APPR-2.** In the console, a person deleting a database, switching on external access or
  starting a major upgrade confirms by typing the database's name. This guards against a
  slip; it is not an approval, and API and MCP calls are not held by it.
- **R-APPR-3.** What stands in for approval is the record and the way back: every action is
  audited with the person and the acting agent (R-OPS-1), deletion protection still refuses
  a delete while it is on (R-LIFE-3), and a deleted database can be restored from its
  backups for its retention period (R-LIFE-4).
- **R-APPR-4.** An `Operation` has a status to which a held state can be added later, so
  that approvals can arrive without a breaking change to the API or the MCP tools.

### 4.4 Provisioning and shape (R-PROV)

- **R-PROV-1.** A database is created from: project, name, flavor, compute preset, storage
  size, shape and Postgres major version. Everything else has a default.
- **R-PROV-2.** Flavors. **Standard** is Postgres with no extensions enabled. **Vector** is
  Standard with `vector` enabled and memory settings suited to vector indexes. A flavor is a
  preset: a Standard database can enable `vector` later.
- **R-PROV-3.** Compute presets, editable by the administrator. Defaults:

  | Preset | CPU | Memory |
  |---|---|---|
  | Small | 0.5 | 1 GB |
  | Medium | 1 | 2 GB |
  | Large | 2 | 4 GB |

  Each preset sets `shared_buffers`, `effective_cache_size`, `work_mem`,
  `maintenance_work_mem` and `max_connections`. Users do not set these.
- **R-PROV-4.** Storage is any size within quota, grows at any time and never shrinks.
  Automatic growth is off by default and can be enabled per database with a ceiling.
- **R-PROV-5.** Shapes. **Single**: one instance. **Highly available**: a primary and one
  replica on different nodes with automatic failover. Either can add read replicas. Shape can
  be changed after creation.
- **R-PROV-6.** Postgres 18 and 19. The catalog offers only versions the administrator has
  published.
- **R-PROV-7.** Each database has exactly one logical database, named after it, and an owner
  role without superuser. The owner role cannot create further logical databases; separation
  inside a database is by schema, and a second database is a second Isotope `Database`.

### 4.5 Connectivity and credentials (R-CONN)

- **R-CONN-1.** Every database has a pooled endpoint (PgBouncer; one instance for Single, two
  for Highly available) and a direct endpoint. Both are stable service names that do not
  change for the life of the database. A read-only endpoint exists when there are replicas.
- **R-CONN-2.** TLS is required on every endpoint.
- **R-CONN-3.** A `Credential` is its own Postgres role with access level `read-only`,
  `read-write` or `owner`, created, rotated and revoked independently of every other. A
  project owner, and a member on a database they created, may issue any of the three.
- **R-CONN-4.** Delivery:
  - **To an application:** a Secret written into a target namespace, holding host, port,
    database, user, password, a connection URI and the CA certificate, pointing at the pooled
    endpoint by default. Isotope writes only into namespaces that carry the opt-in label
    `isotope.splittingatom.io/accept-credentials: "true"`. Nobody sets that label by hand:
    Foundry sets it on its application namespaces (CAT-327), and for any other namespace a
    platform administrator admits it from the console, which sets the label. The credential
    form offers only admitted namespaces.
    Every credential, whatever its access level, points at the primary. When read replicas
    have been added, the Secret also carries the read-only endpoint as separate keys.
  - **To a person:** a time-limited credential returned once through the console (or the
    CLI), shown with a ready-to-paste connection string for desktop tools. It lasts 8 hours
    by default; the administrator can change the default and the maximum.
  - **To an agent:** never. An agent receives the Secret's name and namespace.
- **R-CONN-5.** Rotation updates the role's password and the delivered Secret in place. The
  application picks it up on its next restart.
- **R-CONN-6.** A network policy on each database admits only: namespaces holding a
  credential for it, Isotope's own namespace, the CloudNativePG operator's namespace, and the
  monitoring namespace. Issuing a credential opens the path; revoking the last one for a
  namespace closes it.
- **R-CONN-7.** External access is off by default. When enabled for a database, it gets its
  own hostname, TLS is required, and an allowed-address list is mandatory and cannot be empty.
  The console offers "add my current address", so switching it on is one click; an agent
  passes the addresses in its `update_database` call.
- **R-CONN-8.** Break-glass: a platform administrator can issue a superuser credential for one
  database, valid for at most 24 hours, confirming by typing the database's name. Its issue
  and expiry are audited and shown in the database's history.
- **R-CONN-9.** A person reaches a database without a terminal in two ways. The console's
  query runner (R-UI-4) and the MCP `run_sql` tool work on every database with no network
  setup. A desktop tool on the person's own machine needs external access (R-CONN-7), which
  is requested from the same console screen; that screen says so when external access is
  off, instead of showing a connection string that cannot work.

### 4.6 Extensions and parameters (R-CONF)

- **R-CONF-1.** Extensions are delivered as separate images attached to a standard Postgres
  image. Isotope builds no Postgres images.
- **R-CONF-2.** The catalog contains Postgres's built-in extensions plus the extension images
  the CloudNativePG project publishes. The administrator can narrow the allowed list. Custom
  extensions are not supported.
- **R-CONF-3.** An owner or member enables or disables any allowed extension on a database.
  The request states whether a rolling restart follows.
- **R-CONF-4.** Parameters are changed only through the `ParameterPolicy` allowlist. Each
  entry has a type, a range or set of values, and a flag saying whether a change needs a
  restart. Parameters the platform depends on (replication, archiving, TLS, preset-derived
  memory) are locked.
- **R-CONF-5.** A change that needs a restart is a tracked operation and says so before it is
  accepted.

### 4.7 Scaling, stop and start, deletion (R-LIFE)

- **R-LIFE-1.** Changing the compute preset is done in place where the cluster supports it and
  otherwise by rolling restart, replica first.
- **R-LIFE-2.** Stop removes a database's pods and keeps its storage, backups, credentials,
  endpoints and configuration. Start restores it. Both are manual. There is no automatic stop
  and no wake on connect.
- **R-LIFE-3.** Deletion protection is a per-database switch, on by default for Highly
  available and off for Single. While on, delete is refused.
- **R-LIFE-4.** Deleting a database removes its compute, storage and credentials. Its backups
  remain for its retention period and it can be restored as a new database in that time. Its
  name cannot be reused in the project until they expire.
- **R-LIFE-5.** A project can be deleted only when it has no databases and no retained
  backups.
- **R-LIFE-6.** A stop, resize, upgrade or delete can wait for the object store, because a
  database archives its last changes before it stops.

### 4.8 Backup and restore (R-BKP)

- **R-BKP-1.** Continuous log archiving and a daily base backup are on for every database and
  cannot be turned off.
- **R-BKP-2.** Retention is 7 days by default, settable per database up to an administrator
  ceiling (default ceiling 35 days).
- **R-BKP-3.** Backups go to an `ObjectStore` registered by the administrator. Each project
  uses one. Isotope bundles no object store. The administrator registers a store in the
  console by entering its address, bucket and keys; Isotope tests the connection and keeps
  the keys in a Secret it creates. Creating a database in a project with no working store is
  refused, and the refusal says so.
- **R-BKP-4.** A tested list of object stores is published with each release: AWS S3 and
  RustFS at version 1, others as they pass. The release test suite runs backup, point-in-time
  restore and expiry against each.
- **R-BKP-5.** A `Backup` is a named, on-demand backup kept until deleted.
- **R-BKP-6.** A `Restore` creates a new database in the same project from a named backup or
  from any point in the retention window. The source is untouched. Clone is a restore from the
  latest point.
- **R-BKP-7.** The console shows, per database, the recoverable window, the last successful
  backup and the last archived log position.
- **R-BKP-8.** A failed backup or an archive more than 15 minutes behind raises an alert.

### 4.9 Upgrades (R-UPG)

- **R-UPG-1. Minor.** When the administrator publishes a minor version, each database on that
  major takes it in its next maintenance window. Highly available databases upgrade the
  replica, switch over, then upgrade the former primary. Single databases restart.
- **R-UPG-2.** Each database has a weekly maintenance window, inherited from its project and
  overridable. An owner can defer a pending upgrade, up to an administrator limit (default 4
  weeks), or apply it at once.
- **R-UPG-3. Major.** Started by a project owner or by the member who created the database; offline; in four steps:
  1. **Pre-check.** Changes nothing. Reports blockers, including any enabled extension with no
     image for the target version.
  2. **Rehearsal (optional).** Restores the latest backup into a temporary database, upgrades
     it, reports the duration and any errors, and removes it.
  3. **Upgrade.** Takes a fresh backup, then runs the in-place upgrade. The database is
     unavailable for the duration. Replicas are rebuilt afterwards.
  4. **After.** Refreshes planner statistics and takes a new base backup, since recovery does
     not cross a major version.
- **R-UPG-4.** If the upgrade fails, the database returns to its previous version with no data
  changed. To go back after a success, the owner restores the pre-upgrade backup as a new
  database, losing later writes. The console states this before the upgrade starts.
- **R-UPG-5.** Upgrading Isotope itself, including the bundled operator, is a Helm upgrade and
  does not restart databases outside their maintenance windows unless the release notes say
  so.

### 4.10 Observability (R-OBS)

- **R-OBS-1.** Isotope uses the cluster's Prometheus and bundles none. For every database it
  creates the monitoring objects that make Prometheus scrape it.
- **R-OBS-2.** The chart ships Grafana dashboards and alert rules: failover, storage above
  80%, backup failed, archive lag, replication lag, connections above 80% of the limit,
  database unreachable.
- **R-OBS-3.** The console shows per database: CPU, memory, storage, connections,
  transactions, replication lag, and the recoverable window. The API server reads these from
  Prometheus.
- **R-OBS-4.** A top-queries view per database from `pg_stat_statements`, which is enabled on
  every database.
- **R-OBS-5.** A recent-logs view per database, read from the pods. Postgres logs are emitted
  as structured JSON for the customer's log system. Long-term log search is not provided.
- **R-OBS-6.** Viewers can see all of the above.

### 4.11 Operations and audit (R-OPS)

- **R-OPS-1.** Every change to a database is an `Operation` with a type, requester, acting
  agent if any, steps, status, start and end.
- **R-OPS-2.** Operations on one database run one at a time. A second request either queues or
  is refused with the reason, by operation type.
- **R-OPS-3.** The history database keeps records for periods the administrator can change.
  Defaults: audit entries 2 years; finished operations with step detail 1 year;
  SQL statements (R-OPS-4) 90 days. Records of a deleted database are kept for their normal
  period. Any of the three can be exported as structured logs to the customer's log system.
- **R-OPS-4.** SQL run through the console or MCP server is recorded: who, which database,
  the statement, row count and duration. Result data is not recorded.
- **R-OPS-5.** No secret appears in logs, events, metrics, audit entries, API responses other
  than the one-time person credential, or MCP tool input and output.

### 4.12 API and CLI (R-API)

- **R-API-1.** A versioned REST API under `/api/v1` with an OpenAPI description, covering every
  action in this spec. The console and CLI use nothing else.
- **R-API-2.** Authentication is a Catalyst credential (R-GOV-1), or an Isotope-issued access
  token bound to a Catalyst user and limited to a project or a single database, optionally
  read-only, with an expiry. Isotope access tokens exist only to narrow a person's rights;
  they are stored hashed, and each use rechecks that the person is still active in Catalyst.
- **R-API-3.** Errors state what was wrong and what would be accepted.
- **R-API-4.** The CLI, `isoctl`, covers the same operations, outputs JSON on request, and has a `connect`
  command that obtains a time-limited credential and opens `psql`. It is an optional
  convenience: nothing is available only through it (goal 7). `connect` reaches a database
  only where external access is on (R-CONN-9).

### 4.13 MCP server (R-MCP)

- **R-MCP-1.** MCP over HTTP, authenticated with the same tokens as the API. Every tool call
  runs with the rights of the person the token names.
- **R-MCP-2.** Lifecycle tools:

  | Tool | Purpose |
  |---|---|
  | `list_projects`, `list_databases`, `describe_database` | Discovery and status |
  | `list_catalog` | Flavors, presets, versions, extensions on offer |
  | `create_database`, `resize_database`, `set_extensions`, `set_parameters` | Provision and change |
  | `update_database` | Shape, read replicas, storage size and automatic growth, backup retention, maintenance window, deletion protection, external access |
  | `stop_database`, `start_database`, `delete_database` | Run state and removal |
  | `issue_credential`, `rotate_credential`, `revoke_credential`, `list_credentials`, `list_namespaces` | Access; returns Secret name and namespace only. `list_namespaces` gives the namespaces admitted to receive credentials |
  | `create_backup`, `list_backups`, `delete_backup`, `restore_database`, `clone_database` | Backup and restore |
  | `check_upgrade`, `rehearse_upgrade`, `upgrade_database` | Major upgrade |
  | `list_pending_upgrades`, `defer_upgrade`, `apply_upgrade` | Minor upgrades (R-UPG-2) |
  | `get_operation`, `list_operations` | Track actions |
  | `get_metrics`, `get_logs`, `get_top_queries` | Observation |

- **R-MCP-3.** Data tools: `describe_schema` and `run_sql`. Execution happens inside Isotope
  under a Postgres role derived from the person's rights on that database. Read-only unless
  the database's owner has granted write access to that person. Each call has a row limit and
  a time limit.
- **R-MCP-4.** The server has a read-only mode that disables every changing tool, set per
  token or for the whole installation.
- **R-MCP-5.** No tool call is held for approval (R-APPR-1). A tool that starts a long
  action returns its operation id at once, and the agent follows it with `get_operation`. No
  tool returns a password.
- **R-MCP-6.** Parity. Every action a project owner or member can take in the console has a
  tool, with two exceptions that stay with people in the console: changing a project's group
  bindings, and everything reserved to the platform administrator (object stores, published
  versions, presets, parameter policy, quotas, projects, admitted namespaces and
  break-glass). A release test compares the tool list with the API's user actions
  and fails on a gap.
- **R-MCP-7.** Connecting an agent needs no terminal. A console page shows the MCP server's
  address and creates a token (R-API-2) with a chosen scope and expiry, shown once with
  ready-to-paste settings for common clients. When sign-in for the MCP servers lands
  (CAT-353), the person signs in from their client and pastes nothing.

### 4.14 Console (R-UI)

- **R-UI-1.** Covers every action in this spec for users, and catalogs, presets, object
  stores, parameter policy, quotas, projects and usage for administrators.
- **R-UI-2.** Per database: overview, connect (endpoints and credentials), extensions,
  parameters, backups and restore, upgrades, metrics, top queries, logs, history.
- **R-UI-3.** Withdrawn by decision 50. It was the pending-approvals screen.
- **R-UI-4.** A query runner using the same governed path as `run_sql`. No table editor and no
  schema designer.
- **R-UI-5.** An administrator usage page: number of databases and total CPU, memory and
  storage under management, as current values and as the peak for each calendar month, with
  an export. Price and support terms are outside this spec.
- **R-UI-6.** The console follows the platform's UI library choices
  ([[LLM-notes/ui-library-choices]]) and is usable by keyboard.
- **R-UI-7.** First-run setup. After installation, the first platform administrator to sign
  in is taken through what a database needs before it can be created: register and test an
  object store, publish Postgres versions, confirm the presets and default quota, and admit
  namespaces. Until it is complete, the create screen names what is missing and links to
  it. None of it needs `kubectl` or a hand-written resource.
- **R-UI-8.** No screen tells a person to run a command. Where the console cannot do
  something itself, that is a defect against goal 7.

### 4.15 Packaging (R-PKG)

- **R-PKG-1.** One Helm chart installs the controller, API server, MCP server, console and
  history database, and CloudNativePG with its backup plugin at a pinned version. If
  CloudNativePG is already installed at a supported version, the chart uses it.
- **R-PKG-2.** The customer supplies: Kubernetes 1.35 or later, a storage class that supports
  volume expansion, an S3-compatible store from the tested list, Prometheus, an ingress
  controller with TLS, and Catalyst installed in the same cluster. No identity provider is
  required; a customer who has one configures it in Catalyst.
- **R-PKG-3.** The chart runs a preflight check and refuses to install when a requirement is
  missing, naming it.
- **R-PKG-4.** Stateless components run two replicas. The history database is highly
  available. All containers run as non-root with a read-only root filesystem.
- **R-PKG-5.** No licence key, no outbound calls to Splittingatom, no feature gating.

### 4.16 Platform integration (R-INT)

- **R-INT-1. Foundry.** An agent issues a credential targeting a Foundry application's
  namespace and passes the Secret's name to Foundry's `create_runtime`. This depends on
  CAT-327 (Foundry accepts an existing Secret by name and labels application namespaces).
- **R-INT-2. Kaiju.** Kaiju reaches Isotope only through the MCP server, as an external agent
  would.
- **R-INT-3. Hadron.** No integration in version 1. It was the record of approvals against a
  task, withdrawn by decision 50.
- **R-INT-4. Catalyst.** Isotope depends on Catalyst for users, groups and sign-in (R-GOV-1)
  and on nothing else of Catalyst's. It shares no code and no database with Catalyst, Foundry
  or Kaiju, and none of them depends on Isotope in version 1. The Catalyst side (seeded groups,
  Isotope registered as an OAuth resource and client) is CAT-352.
- **R-INT-5.** When Catalyst is unreachable, nobody can sign in to Isotope or call its API.
  Databases keep serving, failing over and backing up, as in section 3.

## 5. Constraints

- Upstream Postgres only, run by CloudNativePG. No patched Postgres and no Postgres images
  built by Isotope.
- No component under AGPL, and no dependency whose terms forbid offering it as a service.
- Users and agents never need Kubernetes credentials. Agents never receive database
  credentials.
- After installation, no task requires a terminal: not for users, and not for administrators
  in day-to-day operation. Installing and upgrading Isotope itself is a Helm operation and is
  the one exception.
- Isotope is never in the data path between an application and its database, except for SQL
  run through the console and MCP server.
- No secrets in logs, events, metrics, audit entries or the repository.
- Destructive actions on a database (delete, restore that replaces, major upgrade) always have
  a backup behind them.
- The repository is private. Keys, hosts and cluster details stay out of tracked files.
- Every image is built by CI from a commit on `main`.

## 6. Phases

Timing follows the Vision. Each phase ends with a gate the owner approves.

| Phase | When | Contents | Gate |
|---|---|---|---|
| **P0 Foundations** | Q1 2027 | Spec approved; repository and Hadron project created. CAT-328 part 1 (confirm the live cluster, check component compatibility). The anchor journey's database built by hand with CloudNativePG on the current cluster, every manual step recorded. In March: cluster to Kubernetes 1.35 (CAT-328 part 2); extension images with pgvector validated; S2 timing measured; backup and restore proven against RustFS (feeds CAT-326). | A hand-built Postgres 18 database with the pgvector image, pooler, S3 backups and a point-in-time restore runs on the atom cluster at Kubernetes 1.35, and the measured switchover time is recorded. |
| **P1 Engine** | Q2 2027 | R-MODEL, R-PROV, R-CONN (except external access), R-CONF, R-LIFE, R-BKP, R-UPG-1 and R-UPG-2, sign-on and roles (R-GOV-1 to 4) through Catalyst, R-OPS, R-API, the Helm chart (R-PKG) without the console. CAT-327 lands in Foundry. | From the API alone: create both flavors in both shapes, issue a credential into a labelled namespace and connect from it, resize, stop and start, restore to a point in time, take a minor upgrade in a window, and be refused when over quota. Killing the control plane leaves databases serving. |
| **P2 Product** | Q3 2027 | Confirmations (R-APPR), major upgrade (R-UPG-3 to 5), external access (R-CONN-7), break-glass (R-CONN-8), observability (R-OBS), MCP server (R-MCP), console (R-UI), CLI, preflight, documentation. | Section 7 passes on a clean cluster. The anchor journey's database step runs through Isotope: a Kaiju agent creates a database and issues a credential, and a Foundry application connects with no one handling a password. |

P1 does not wait for any identity work: Catalyst's login, groups and introspection exist
today, and the API server uses them from the first day. No static-token path and no
development identity provider is built.

## 7. Acceptance criteria

| # | Criterion |
|---|---|
| ac-1 | `helm install` on a clean Kubernetes 1.35 cluster that meets R-PKG-2 yields a working Isotope; on a cluster missing a requirement, the preflight names it and nothing is installed. |
| ac-2 | A project member creates a Standard and a Vector database in each shape from the console, the CLI and the API, and `CREATE EXTENSION vector` is already satisfied on Vector. |
| ac-3 | A Standard database gains `vector` later without being recreated. |
| ac-4 | An application in a labelled namespace connects through the pooled endpoint using only the delivered Secret; a pod in a namespace without a credential cannot reach the database. |
| ac-5 | Issuing a credential to a namespace without the opt-in label is refused. |
| ac-6 | Revoking one credential stops that consumer and no other. Rotating one updates its Secret in place. |
| ac-7 | No password appears in any MCP tool result, API response other than the one-time person credential, log line or audit entry (checked by test). |
| ac-8 | Deleting the primary pod of a Highly available database causes an automatic failover, and clients reconnect to the same endpoint. |
| ac-9 | A compute resize and a minor upgrade on a Highly available database each interrupt a continuous write test for no longer than the S2 figure measured in P0. |
| ac-10 | Storage grows without downtime; a request to shrink is refused. |
| ac-11 | A database is restored to a chosen point in time as a new database; a deleted database is restored from its retained backups. |
| ac-12 | Backup, point-in-time restore and expiry pass against each store on the tested list. |
| ac-13 | A minor version published by the administrator reaches a database in its next window, can be deferred up to the limit, and not beyond. |
| ac-14 | A major upgrade from 18 to 19 runs pre-check, rehearsal and upgrade; a pre-check with a blocking extension changes nothing; a forced failure returns the database to 18 with data intact. |
| ac-15 | A request that would exceed any of the four quota limits is refused with the numbers, through the API and through a direct resource apply. |
| ac-16 | An agent's `create_database` and `delete_database` run without waiting for anyone, and each is audited with the person and the agent. In the console, deleting a database requires typing its name. A delete is refused while deletion protection is on. |
| ac-17 | A viewer can see metrics, logs and history and cannot connect or change anything. |
| ac-18 | `run_sql` refuses a write for a person without write access, enforces its row and time limits, and records the statement. |
| ac-19 | With the API server, MCP server, console and controller all stopped, existing databases serve, fail over and archive; on restart nothing is lost. |
| ac-20 | Stop frees the database's CPU and memory quota and keeps its data; start restores it at the same endpoints. |
| ac-21 | Every action above appears in the database's history with requester, acting agent where there is one, and outcome. |
| ac-22 | The dashboards and alerts ship with the chart, and a forced backup failure raises its alert. |
| ac-23 | On a fresh installation, using a browser and nothing else: an administrator completes first-run setup, and a member creates a database, issues a credential to an admitted namespace, runs a query, restores to a point in time and deletes the database. |
| ac-24 | Using an MCP client and nothing else: an agent creates a database, issues a credential, runs a query, changes its shape and storage, rotates the credential and takes a backup. The parity test of R-MCP-6 passes. |

## 8. Out of scope

| Item | Note |
|---|---|
| Online major upgrade (S5) | The release after version 1. |
| Approval of agent actions and of delete, external access and major upgrade | Later. Version 1 audits and confirms instead (decision 50). |
| Git-style branching, by copy-on-write storage or DoltgreSQL | Later; to be evaluated after version 1. |
| Valkey or any second engine | Later; the model leaves a seam (R-MODEL-1). |
| Restore in place | Later; the operator does not support it. |
| Automatic stop when idle, wake on connect, scale to zero | Later, with a gateway. |
| Custom extensions | Candidate for the next release. |
| Multi-cluster, cross-cluster replicas, multi-region | Not planned. |
| A third shape with synchronous replication | Later. |
| Table editor, schema designer, backend-as-a-service features | Not planned. |
| Licence keys and usage metering | Later, if needed. |
| Bundled object store, Prometheus or storage system | Not planned. |
| Moving Catalyst's, Foundry's or Kaiju's own databases onto Isotope | Not in version 1; Kaiju never. |
| Postgres 17 and earlier | Not supported. |

## 9. Dependencies

| Dependency | Tracked in | Needed by |
|---|---|---|
| Cluster at Kubernetes 1.35 | CAT-328 | P0 gate |
| Foundry accepts a Secret by name and labels application namespaces | CAT-327 | P2 gate; R-INT-1 |
| A maintained object store for the platform | CAT-326 | Not blocking; P0's RustFS test feeds it |
| Catalyst seeds Isotope's groups and registers Isotope as an OAuth resource and client | CAT-352 | P1 |
| A sign-in switch for web applications apart from the MCP one, so turning MCP sign-in off does not lock people out of Isotope | CAT-369 | P1 |
| Catalyst's introspection contract, version 1 | `docs/external-integration/auth-introspection.md` in CatalystPlatform | P1 |
| The anchor journey run and its gap list | [[Product/Spec - Anchor Journey Milestone 1]] | Input to P1 |

## 10. Not yet verified

| Assumption | How it is checked |
|---|---|
| ~~The live cluster's Kubernetes and containerd versions~~ | Confirmed 2026-12-30: k3s 1.35.12, containerd 2.2.10, all seven nodes (CAT-328) |
| Switchover on our hardware meets the 10-second target in S2 | Measured in P0 |
| Extension images work on k3s with the installed containerd | P0, after the upgrade |
| RustFS works with the backup plugin for backup, restore and expiry | P0 |
| In-place pod resize works on the cluster's storage and runtime | P1; rolling restart is the fallback |
| How external access is exposed per database (a load balancer per database, or TLS passthrough on shared ingress) | Chosen in P1 after a test on Traefik |
| Foundry's optional egress restriction admits project namespaces | CAT-327 |

## 11. Open questions

1. ~~**The name.** Does "Isotope" stand, given an active cloud-native Linux distribution of the
   same name with an `isotope` command and taken package names?~~ Resolved 2026-12-26: the
   owner keeps Isotope. The check found no database product with the name; the alternative
   checked, Isomer, was worse (an existing Postgres product, IsomerDB, with an operator and
   control plane). The CLI binary is `isoctl`, since a bare `isotope` command is already shipped by another
   project (owner, 2026-12-26). Container images are published under the Splittingatom
   registry path, so they need no further qualifying. Neither check was a legal clearance.
2. ~~**Logical databases.** More than one inside an Isotope database?~~ Resolved 2026-12-26:
   one, and the owner role cannot create more (R-PROV-7).
3. ~~**Stand-in sign-on for P1.**~~ Resolved 2026-12-26 as a development Dex; replaced on
   2026-12-27 by decision 47: Catalyst is the identity source from the first day.
4. ~~**Approval when an agent acting for an owner requests a tier 2 action.**~~ Resolved
   2026-12-26: one project owner's approval is enough and may be the requester's own. This
   replaced the second-owner rule (section 4.3).
5. ~~**Read replicas and credentials.**~~ Resolved 2026-12-26: credentials point at the
   primary; the read-only endpoint is supplied as extra keys when read replicas exist
   (R-CONN-4).
6. ~~**Retention of the audit trail.**~~ Resolved 2026-12-26: 2 years, 1 year and 90 days by
   kind, adjustable, with export (R-OPS-3).
7. ~~**Commercial terms.**~~ Resolved 2026-12-26: kept out of the spec. The product measures
   what any price basis needs (R-UI-5); price, support terms and licence text are decided in a
   separate document before the first installation at a second organization.

8. ~~**Whether Catalyst super admins should automatically be Isotope platform
   administrators.**~~ Resolved 2026-12-29: yes (decision 54). Changed 2026-12-30:
   no (decision 57).
9. **Kaiju agents.** Kaiju keeps its own accounts (owner, 2026-12-27), so a Kaiju agent
   reaches Isotope with its person's Catalyst personal API key. How a person connects their
   Kaiju account to Catalyst and how Kaiju stores and rotates that key is the Vision's open
   question 4 and is not designed here.
10. ~~**Does `isoctl` stay in version 1?**~~ Resolved 2026-12-29: yes, as optional
    (decision 52).
11. ~~**Does the no-terminal rule extend to installation?**~~ Resolved 2026-12-29: no, Helm
    stays (decision 51).
12. ~~**Desktop tools on a private database.**~~ Resolved 2026-12-29: external access, made
    one click in the console (decision 53). No gateway in version 1.
13. **Approvals and the Vision.** Decision 50 sets aside the Vision's fifth principle for
    version 1. When approvals return, and whether they come back switched on or off by
    default, is not decided.
14. ~~**Catalyst super admins under decision 56.** Introspection does not say who is one, so
    decision 54 could not be met.~~ Resolved 2026-12-30: only the group "Isotope
    Administrators" gives the role (decision 57).

## 12. Decisions

Resolved with the owner on 2026-12-26, one question at a time. Dates are all 2026-12-26.

| # | Question | Decision | Rationale |
|---|---|---|---|
| 1 | Tenancy hierarchy | Project, then database. One CloudNativePG cluster per database. One namespace per project. | Each database gets its own resources, backups and upgrades; the namespace is one place for quotas, network policy and roles. |
| 2 | Source of truth | Our own Kubernetes custom resources (`Project`, `Database`, `Backup`, `Operation`), plus a small Postgres for audit and operation history. | Declarative GitOps for free; survives a control-plane outage; Kubernetes is a poor long-term audit store. |
| 3 | Enforcement point | Only the API server writes resources for users and agents. Administrators may apply resources directly; an admission check applies the same validation and quotas. | Users and agents need no Kubernetes access; one place to enforce approvals; GitOps kept without a path around quotas. |
| 4 | Credential model | A named credential per consumer: its own Postgres role, scoped read-only, read-write or owner, rotated and revoked alone. Applications get a Secret; people get time-limited credentials; agents never receive a password. | Revoke one consumer without breaking others; audit names who connected; meets the Vision's brokered-access rule. |
| 5 | Topology | Two shapes: Single (one instance) and Highly available (primary plus one replica on another node). Extra read replicas optional. Changeable later. | Covers cheap development and safe production without exposing replication settings. |
| 6 | Postgres versions and extension delivery | Postgres 18 and 19 only. Extensions are separate images. Kubernetes 1.35 minimum. | Postgres, extensions and data stay independent; no Postgres images of our own to maintain. |
| 7 | Extension catalogue | Curated from the CloudNativePG project's extension images plus built-ins; the administrator can narrow it. Vector is Standard with pgvector enabled and tuned memory. No custom extensions in version 1. | Useful catalogue with no image building; customer-supplied extensions are where upgrade blockers come from. |
| 8 | Minor upgrades | Automatic in a weekly maintenance window once the administrator publishes a version. Owners can defer up to an administrator limit or apply early. | Manual-only leaves databases unpatched; the publish step keeps control with the customer. |
| 9 | Major upgrades in version 1 | Owner-initiated and offline: pre-check, optional rehearsal on a restored copy, fresh backup, in-place upgrade. Rollback by operator revert on failure or by restoring the pre-upgrade backup. Online upgrade follows version 1. | Already ahead of the open control planes; the online upgrade is the largest build and would delay everything else. |
| 10 | Object storage | Bring your own S3-compatible store; none bundled. Published tested list with release tests: AWS S3 and RustFS first, SeaweedFS once it passes. | MinIO's community edition was archived 2026-04-25; a tested list makes "S3-compatible" a support statement. |
| 11 | Backup policy and restore | Continuous archiving and daily base backups always on. Retention 7 days by default up to an administrator ceiling (35 suggested). Named on-demand backups. Restore and clone always create a new database. Backups kept after delete for the retention period. | Removes the unbacked-up database; deletion becomes recoverable; matches what the operator supports. |
| 12 | Network exposure | Private by default, with a network policy admitting only namespaces that hold a credential. External access per database by request: own hostname, TLS, mandatory allowed-address list, approval-gated. | Smallest attack surface for the anchor journey; laptop access without cluster credentials. |
| 13 | Roles | Platform administrator, project owner, project member, project viewer. An agent has the role of the person it acts for. Roles map from identity-provider groups. | Answers who can delete, approve and look; fixed roles can be decomposed later. |
| 14 | Approvals | Agent-initiated create, credential issue, resize, restore and clone are approved by the person the agent acts for. Delete, external access and major upgrade need a second project owner, from anyone; the platform administrator is the fallback for single-owner projects. Reads and on-demand backups are never gated. | Keeps a person in the loop on agent actions that cost resources or open access; a second person on destructive, exposing or downtime actions. |
| | | *The second-owner part of decision 14 was withdrawn by decision 43.* | |
| 15 | Quotas | Per project: total CPU, memory, storage and number of databases, with a default for new projects. Enforced by the API server and admission check, mirrored into a namespace resource quota. Backup storage reported, not capped. | Protects a shared four-node cluster from runaway creation; storage growth is checked. |
| 16 | Sizes | Compute presets, administrator-editable: Small (0.5 CPU, 1 GB), Medium (1 CPU, 2 GB), Large (2 CPU, 4 GB). Each carries tuned Postgres memory settings. Storage chosen separately, grow-only, automatic growth off by default. | One-line requests for agents; compute and storage scale independently. Sizes set by Chris. |
| 17 | Pooling | Every database has a pooled endpoint (PgBouncer) and a direct endpoint. Application credentials default to the pooled one. Connection limits follow the preset. | Small databases run out of connections quickly; one connection story for every database. |
| 18 | Postgres parameters | A validated allowlist that the administrator can widen or narrow. Restart-required changes are flagged and tracked. Platform-critical settings are locked. | Real tuning without breaking backups, failover or upgrades. |
| 19 | Superuser | Owner role without superuser by default. Break-glass: an administrator can issue a time-limited superuser credential for one database, approved and audited. | Platform keeps its guarantees; self-hosted customers get a visible path instead of an invisible one. |
| 20 | Observability | Use the cluster's Prometheus; bundle nothing. Ship dashboards and alert rules. In-product charts, top-queries view and recent-logs view through the API server. | Matches Kaiju and Foundry; in-product views are what separate a service from an operator. |
| 21 | MCP scope | Lifecycle tools and data tools. SQL runs inside the product under a role derived from the acting person's rights; read-only unless the database owner grants write. Tokens scoped to a project or database, a server-wide read-only mode, row and time limits. | Agents need a governed way to run SQL or they will ask for credentials; lifecycle MCP is the open ground. |
| 22 | UI and CLI | A full web console covering the whole scope, including a pending-approvals screen and a simple query runner. No table editor or schema designer. A thin CLI with a `connect` command. | Console is table stakes and the approvals screen is required by the Vision; the table editor is Supabase's ground. |
| 23 | Packaging | One Helm chart bundling the control plane, its history database and a pinned CloudNativePG with the backup plugin; an existing supported CloudNativePG can be used. The customer supplies Kubernetes 1.35, expandable storage, S3, Prometheus, ingress with TLS and the identity issuer. The history database is a plain CloudNativePG cluster, not an Isotope `Database`. | We must control the operator version; the control plane never depends on itself to start. |
| 24 | Timing | The Vision's order. Q1 2027: spec, cluster to Kubernetes 1.35, anchor-journey database built the version 1 way. Q2: custom resources, controller and API server with a stand-in for sign-on. Q3: console, MCP, approvals, release. | Does not compete with identity and packaging; avoids building a user store the Vision says to remove. |
| 25 | Foundry handoff | Isotope writes a Secret with the connection details into the app's namespace and admits that namespace; the agent passes only the Secret's name to Foundry. Isotope may write only into namespaces with an opt-in label. Foundry needs two changes: reference an existing Secret, and expose that in its MCP `create_runtime` tool. | No credential reaches the agent; no private back door between products; one copy of the secret. |
| 26 | Languages | Go for the controller, API server and MCP server. TypeScript and React for the console. | One set of types from request to cluster; CloudNativePG and controller tooling are Go; the Foundry MCP server is precedent. |
| 27 | Stop, start and deletion | Manual stop and start; a stopped database keeps storage, backups, credentials and endpoints and uses no compute quota. Deletion protection on by default for Highly available. Names cannot be reused until backups expire. A project must be empty to delete. No automatic stop or wake-on-connect. | Cheap to offer through hibernation; automatic stop without wake-up produces confusing failures. |
| 28 | The mandatory requirement | Five testable properties (below). Four in version 1; the online major upgrade after it. Instant clone is deferred with branching and not promised. Targets confirmed on our cluster in Q1 before the spec commits to them. | Version 1 can truthfully claim the requirement for everything except major versions. |
| 29 | Room for other engines | An `engine` field accepting only `postgres`; engine-neutral fields kept apart from a Postgres section; Postgres logic behind one internal interface. No plugin system. | Adding Valkey or DoltgreSQL later is not a breaking change; avoids OpenEverest's rewrite. |
| 30 | Name | **Isotope.** Ticket prefix `ISO`, API group `isotope.splittingatom.io`. Private repo and own Hadron project created when the spec is approved. No trademark or package-name check has been run. | Flavors are variants of one element; the name is baked into things that are painful to rename. |
| 31 | Licence enforcement | None in version 1: no key, no phone-home, no feature gating. An administrator usage page reports databases and total CPU and memory under management. | First customers are few and known; an expired key is a new way to cause an outage. |
| 32 | Deployment boundary | One cluster per installation. Existing databases keep running, failing over and backing up when the control plane is down. Two replicas of each stateless control-plane part; the history database is highly available. | Multi-cluster changes identity, networking and the model; nothing in the anchor journey needs it. |

Follow-ups decided in the same session:

| # | Follow-up | Decision |
|---|---|---|
| 33 | Vision | Updated with the name, the flavors as presets, the five-property requirement, the Secret-by-name handoff, bring-your-own S3, later options and the preparation schedule. |
| 34 | The platform's MinIO | Recorded as a gap; a replacement is evaluated in Q1 2027 starting from Isotope's RustFS tests (CAT-326). No migration now. |
| 35 | Foundry Secret-by-name support | After the anchor journey, targeted at Q2 2027 (CAT-327). |
| 36 | Foundry docs on environment-variable scopes | Corrected against the code. |
| 37 | Cluster to Kubernetes 1.35 | March 2027, after the milestone (CAT-328). The anchor journey's database is built without extension images. |
| 38 | Folder name | Research in `ProductDiscovery/Isotope/`; this spec in `Product/Isotope/`. |
| 39 | Name after the conflict check | Keep Isotope. Isomer was checked as an alternative and rejected. The CLI binary is `isoctl`. |
| 40 | Logical databases | One per Isotope database. The owner role cannot create more. |
| 41 | Sign-on during the Q2 build | ~~OIDC from the first day against a development Dex. No static tokens.~~ Replaced by decision 47. |
| 42 | An agent requests a tier 2 action | The approval of the person the agent acts for is enough. |
| 43 | Tier 2 for people acting directly (reopens decision 14) | One project owner approves and may be the requester. An owner acting directly types the database's name. Break-glass stays with the platform administrator. The second-owner rule in decision 14 is withdrawn. |
| 44 | Read-only credentials | Point at the primary through the pooled endpoint. Read-only endpoint as extra keys only when read replicas have been added. |
| 45 | Retention | Audit and approvals 2 years; finished operations 1 year; SQL statements 90 days. Adjustable. Export to the customer's log system. |
| 46 | Commercial terms | Out of the spec. The usage page adds monthly peaks and an export. |
| 47 | Identity source (replaces decisions 13 in part, 23 in part, and 41) | Catalyst is the only identity source in version 1: sign-in through the Catalyst login page, every credential validated by Catalyst's introspection, roles driven by Catalyst groups. Identity sits behind one interface so direct OIDC can be added later. Decided 2026-12-27. |
| 48 | Why | Proofs of concept must be easy, and Catalyst can serve a customer with no identity provider. The platform is Kaiju on top of shared services centered on Catalyst; Isotope is one of them and requires Catalyst. Decided 2026-12-27. |
| 49 | No terminal | Once Isotope is running, a user does everything through the console or the MCP server and never needs a terminal. Decided 2026-12-29. Applied as goal 7, R-CONN-4 and 9, R-BKP-3, R-API-4, R-MCP-2 and 5 to 7, R-UI-7 and 8, ac-23 and ac-24. |

| 50 | Approvals (withdraws decisions 14, 42 and 43, and the approval parts of 12, 19 and 22) | None in version 1. Nothing an agent or a person does waits for someone else, including delete, external access and major upgrade. Everything is audited, and a deleted database stays recoverable from its backups. Approvals come in a later release. Ease of use comes before security for now. Decided 2026-12-29. |
| 51 | Installation | Helm stays. The no-terminal rule starts once Isotope is running. Decided 2026-12-29. |
| 52 | CLI | `isoctl` stays in version 1 as optional. Decided 2026-12-29. |
| 53 | Desktop tools | Through external access, with the address list still mandatory and an "add my current address" action in the console. No gateway. Decided 2026-12-29. |
| 54 | Catalyst super admins | ~~Automatically Isotope platform administrators. Decided 2026-12-29.~~ Replaced by decision 57. |
| 55 | Console-only actions | Project group bindings and all platform-administrator actions, break-glass included, are not MCP tools. Decided 2026-12-29. |
| 56 | How the console signs people in (changes the sign-in part of decision 47) | As a registered OAuth client of Catalyst (authorization code with PKCE), the way Hadron does, instead of a return address on the login page. Catalyst stays the only identity source. Decided 2026-12-30. |
| 57 | Who is an Isotope platform administrator (replaces decision 54) | Members of a new Catalyst group, "Isotope Administrators", and nobody else. Catalyst super admins get nothing automatically. Decided 2026-12-30. |

Choices made while applying decisions 49 to 55, not yet put to the owner: a platform
administrator admits namespaces from the console (R-CONN-4); with approvals gone, a member
may delete, expose and major-upgrade the databases they created, and an owner any database
in the project (R-GOV-2); typed confirmation in the console is kept for those three actions
(R-APPR-2); a member may issue a credential of any access level on a database they created
(R-CONN-3); a person's credential lasts 8 hours by default (R-CONN-4). The spec was
finalized on 2026-12-29 with these as written; changing one is an ordinary spec change.

Choices made while writing this spec, not yet put to the owner: replicas count against quota
and poolers do not (R-GOV-4); break-glass
credentials last at most 24 hours (R-CONN-8); the deferral limit for
minor upgrades defaults to 4 weeks (R-UPG-2); one operation at a time per database (R-OPS-2);
the opt-in label name (R-CONN-4); the alert thresholds in R-OBS-2 and R-BKP-8.
