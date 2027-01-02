# Isotope

The database product of the Splittingatom platform: a control plane, installed into a
Kubernetes cluster, through which people and agents provision Postgres databases and which then
owns their lifecycle. It runs upstream Postgres with CloudNativePG.

**The spec** is `Product/Isotope/Spec - Isotope v1.md` in the factory vault, two folders above
this repository; `docs/spec/isotope-v1.md` is a copy, and the vault file wins. Requirement ids
(R-CONN-4) and acceptance criteria (ac-4) in tickets refer to it. Its section 12 records the
decisions Chris took. Do not reopen them: if one is unworkable, stop and ask.

## Non-negotiables

- **No secret where it does not belong.** No password, key or token in a log line, event, metric,
  audit entry, error body, MCP tool input or output, or API response. The one exception is the
  one-time credential a person asks for. Object store keys and database passwords live in
  Kubernetes Secrets that Isotope creates.
- **Agents never receive a database credential.** No tool returns a password, or a connection
  string containing one. An agent gets the Secret's name and namespace.
- **Upstream Postgres only**, run by CloudNativePG: standard images plus the CloudNativePG
  project's extension images. No patched Postgres, no Postgres or extension images of our own.
- **No AGPL component**, and no dependency whose terms forbid offering it as a service. This
  covers images and charts too, which the CI check does not see.
- **Users and agents never need Kubernetes credentials.** The API server is the only writer of
  Isotope resources for them. The admission check applies the same validation and quota to an
  administrator's direct apply.
- **Never in the data path** between an application and its database, except for SQL run through
  the console and MCP server. With every Isotope component stopped, databases keep serving,
  failing over and backing up.
- **A backup stands behind every destructive action** on a database.
- **Nothing tells a person to run a command.** After the Helm install, everything is possible in
  the console, and everything a user does is an MCP tool. A gap is a defect.
- **No approvals in version 1.** What role and quota allow runs at once, so the audit trail,
  deletion protection and restore-after-delete must be complete. An operation's status leaves
  room for a held state.
- **Catalyst is the only identity source.** No users, passwords or login page here, no static
  tokens, no development identity provider.
- **The repository is private, and still:** no keys, hosts, addresses or cluster details in
  tracked files, commit messages, pull requests or ticket text. Use `example.com`.
- **Images are built by CI from a commit on `main`.** Never deploy a local build.
- **Errors say what was wrong and what would be accepted.** A quota refusal states the requested
  and the available amounts.

## Layout

| Path | What |
|---|---|
| `cmd/isotope-controller`, `cmd/isotope-api`, `cmd/isotope-mcp` | The three servers, one Go module. Entry points only; logic goes in `internal/`. |
| `cmd/isoctl`, `internal/isoctl` | The optional command-line client. Its commands come from the description of the API; a test fails if the console lacks one. |
| `api/v1alpha1` | The resources, as Go types. After changing one, run `make generate`. |
| `config/` | Generated: the resource definitions (`crd`), the controller's permissions (`rbac`) and the admission check's registration (`webhook`). The chart installs them. |
| `internal/controller` | Turns resources into what they describe. Its permissions are markers beside the code; the tests run with exactly those. |
| `internal/admission` | The check every write passes, served by the controller binary. |
| `internal/project` | What both of these know about a project. |
| `internal/settings` | The limits in force: what the administrator set in `PlatformSettings`, and for the rest the flags that the chart sets. |
| `internal/engine` | The seam to the software that runs a database. Only `internal/engine/postgres` may import CloudNativePG, and only `cmd/` may import that package; a test checks both. |
| `internal/objectstore` | Tests, registers and reads S3-compatible stores. The backups themselves are made by the Barman Cloud plugin. |
| `internal/api` | The REST API: types, roles, errors. Its OpenAPI description, `docs/api/openapi.yaml`, is generated. |
| `internal/invalid` | A refusal that names the field at fault, kept through Kubernetes. |
| `internal/maintenance` | When a database's weekly window is, and when work in it may start. |
| `internal/engine/postgres/major.go` | A major upgrade, step by step: check, backup, stop, switch, and back again if it fails. Each major version of a database has a backup folder of its own, and the state before an upgrade is kept as a `DeletedDatabase`. |
| `internal/api/sql.go`, `internal/engine/postgres/sql.go` | SQL for people and agents. Each statement runs under a Postgres role of its own, made for it and removed after it, never in a session of Isotope's own role, and is recorded before it runs. |
| `internal/prometheus` | Reads the cluster's Prometheus. What to ask about a database is in the engine (`internal/engine/postgres/insight.go`). |
| `internal/apply` | Writes what Isotope makes for a resource, by server-side apply. |
| `internal/identity` | Who a caller is and what they may do: the `Provider` seam with Catalyst behind it, access tokens, roles. Every check of rights goes through `Principal.May`. `catalysttest` stands in for Catalyst in tests only. |
| `internal/operation` | What an operation is called, who asked for it, and when another may start. The rule for each type is in its package comment. |
| `internal/signin` | Signs people in to the console through Catalyst. The tokens stay on the server; the browser has a cookie. |
| `internal/mcp` | The tools for agents: a client of the API that passes on the caller's credential and has no rights or state of its own. No tool may ask for a personal credential. `TestAgent` in `internal/api` uses every tool, and `TestToolsCanDoWhatTheAPICan` fails when the API can do something for a person that no tool can. |
| `internal/history` | The control plane's own Postgres: access tokens, audit entries, finished operations, SQL statements. Migrations are numbered files, applied in order at start; never edit one that is on `main`. |
| `internal/kubetest`, `internal/pgtest` | Start a real Kubernetes API server, and a real Postgres in Docker, for a test. `pgtest.Operator` makes the databases of a test without pods in that Postgres. |
| `charts/isotope/monitoring`, `test/alerts` | The alert rules and dashboards, by hand, and tests of every rule that `make chart` runs with Prometheus' own tool. `docs/monitoring.md` explains them. |
| `test/e2e` | End-to-end tests, with the build tag `e2e`. They run the controller against `hack/e2e.sh`'s cluster. |
| `test/gate` | The steps of the P1 gate, through the API of an installation that is there. `hack/gate.sh` says what it needs. |
| `internal/process` | What every binary shares: `version` command, JSON logs, `/healthz`, `/readyz`, clean shutdown. |
| `internal/version` | Version and commit, set by CI at link time. |
| `console/` | Web console: TypeScript, React, Vite, Tailwind, Base UI, TanStack Query. `src/api/schema.ts` is generated from `docs/api/openapi.yaml`. `browser/` has the browser tests, started by `internal/api/browser_test.go`; every new screen gets one, by keyboard and with the accessibility check. `journey.spec.ts` runs against a real installation, from `TestJourneys`. Follow the vault's `LLM-notes/ui-library-choices.md` for libraries. |
| `charts/isotope/` | The Helm chart, with CloudNativePG and its backup plugin as pinned dependencies kept in `charts/`. `make generate` copies `config/` into its `files/`. |
| `test/chart`, `hack/chart.sh` | Install and upgrade the chart on throwaway clusters, with the build tag `chart`. `TestJourneys` does there what people and agents do, with nothing but the product and a stand-in for Catalyst, and stops Isotope and Catalyst to see that databases go on. At the end it looks for every secret there was in everything that was said: answers, logs, events, metrics and resources. |
| `build/` | `Dockerfile` for the Go binaries (`--build-arg BINARY=`), `console.Dockerfile`, `nginx.conf`. |
| `hack/licencecheck` | The licence check. Add a licence to its accepted list only after reading its terms. |
| `hack/smoke-image.sh` | Runs an image non-root with a read-only root filesystem. |
| `test/stores/`, `hack/stores` | The object stores that are tested, and what was found. `make test-stores` runs them and makes `docs/object-stores.md`. |
| `docs/gates/` | The evidence for each phase's gate, for the owner to approve. |
| `docs/guides/` | The guides for people. Outside `install.md` none tells anybody to run a command; a test checks that, their links, and the list of tools. |
| `docs/spec/` | The copy of the spec. |
| `docs/external-access.md` | How a database is reached from outside the cluster, and why that way. |
| `docs/p0/` | The database built by hand (ISO-2): manifests, scripts that check it, and what was surprising. Read it before writing controller code. |

Keep this table and the commands below true as the repository grows.

## Build and test

```bash
make -j test    # Go tests with the race detector, console tests
make -j lint    # go vet, golangci-lint, console lint and build, chart lint, licences
make e2e        # the real CloudNativePG, backup plugin, Prometheus and an object store on a throwaway cluster, about seven minutes; KEEP=1 keeps it
make test-browser # the built console in a real browser, with the API behind it; HOLD=1 keeps it up to look at
make test-chart # the chart, installed and upgraded on two throwaway clusters, about ten minutes
make test-journeys # the whole product on a throwaway cluster, used as people and agents use it
make test-stores  # backup, restore and expiry against each object store in test/stores/stores.yaml
make build      # binaries into bin/
hack/build-isoctl.sh  # the command-line client for each system, as CI builds it
make generate   # config/, docs/api and generated Go, from the types and markers in api/ and internal/
```

Needs Go, Node and Docker. `make` builds pinned `golangci-lint`, `helm` and `kind` into `bin/`
when a target needs them. TypeScript stays on 6.0 until `typescript-eslint` supports 7.

- Write tests with the code, refusals as well as the happy path. Controller and API tests run
  against a real Kubernetes API with a real CloudNativePG, not a fake.
- When something fails, fix the defect and add the test that would have caught it. Never weaken a
  test, widen a check or add a bypass to get to green.
- Measure rather than assume, and record how. Report a partial run as partial.

- The images in the default catalog are pinned by digest and change together: an extension built
  for a newer minor version of Postgres can stop an older server from starting. After changing
  one, run `hack/postgres-settings.sh`, which asks the new images for the settings they know, and
  then `make e2e`, which loads every extension and sets every parameter of the default policy.

## Workflow

**Hadron** holds the tickets: project `isotope`, spec `ISO-S1`. Work with it through its MCP tools
(`hadron_*`), which Claude Code connects to in this repository. Start every session with
`hadron_brief`.

1. Follow the recorded dependencies, not the ticket numbers. When a ticket's blockers are done and
   you are about to start it, move it from `backlog` to `ready` with `hadron_update`, and claim it
   with `hadron_take`, giving your name as `agent`. One at a time.
2. Log progress with `hadron_report`. Record each acceptance criterion with its evidence.
3. **Report usage on every ticket**, as `cost` in `hadron_report` or `hadron_complete`: the tokens
   spent since your last report, those of your sub-agents included. Each report is added to the ones
   before, so never send the same tokens twice. When a tool gives only a total, send it as
   `tokens_in`. Without a figure from a tool or a bill, send your best estimate of the tokens, leave
   `measured` out, and leave `dollars` out instead of guessing a price.
4. Finish with `hadron_complete`, before the merge: a summary that says what was and was not
   verified, the commit, the pull request and the real test output. After the merge move the ticket
   to `done` with `hadron_update`; Hadron does not do that by itself.
5. Store durable conventions and gotchas with `hadron_remember`. File new work with `hadron_file`.

If the tools are missing, run `claude mcp get hadron` in the main clone and tell Chris. Until they
are back, use the REST API from the vault root. There is no `jq` on the factory machine; use
`python3`.

```bash
eval "$(Secrets/hadron-env.sh isotope)"
BASE="$HADRON_API_URL/api/v1/projects/$HADRON_PROJECT"; AUTH="X-API-Key: $HADRON_API_KEY"
curl -s -H "$AUTH" "$BASE/ignite?agent=<your-id>"
curl -s "$HADRON_API_URL/api/v1/agent-api"            # the API reference
```

**Git.** One branch and one pull request per ticket: `iso-<n>-<short-name>`, `(ISO-n)` in commit
messages, merged to `main`. Get CI green and tell Chris; do not merge your own pull request unless
he says you may. Use a git worktree when another session may be in this clone.

**Stop and ask Chris**, with a decision in Hadron, when a spec decision is unworkable, a measured
figure misses the spec's target, something cluster-wide or a credential is needed, a `catalyst`
ticket is in the way, or a gate (ISO-6, ISO-27, ISO-51) is ready. Carry on with other tickets
meanwhile. Other choices are yours: make them, and write the reason on the ticket and in the pull
request.

## The shared cluster

It is live and other products run on it. Use a local throwaway cluster first. On the shared one,
work only in namespaces you create, named `iso-…`, and delete them afterwards; never touch another
namespace. Anything cluster-wide (operators, custom resource definitions, cluster roles, storage
classes, shared ingress, nodes) needs Chris first. Never upgrade Kubernetes, k3s or containerd,
never read another product's data, and never point a test at the platform's live buckets. Say in
the ticket and the pull request what you deployed and whether it is still there.
