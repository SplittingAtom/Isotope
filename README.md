# Isotope

A self-hosted Postgres control plane. People and agents provision Postgres databases in a
Kubernetes cluster through a web console or an MCP server, and Isotope owns their lifecycle:
credentials, extensions, scaling, backup and restore, upgrades, metrics and deletion. It runs
upstream Postgres with CloudNativePG and uses Catalyst for users and sign-in.

## Guides

- [Install](docs/guides/install.md): what it needs, the chart, upgrading Isotope
- [Administer](docs/guides/administer.md): first-run setup, object stores, the catalog, projects and quotas, emergencies
- [Use](docs/guides/use.md): create a database, connect, back up, restore, upgrade
- [Connect an agent](docs/guides/agents.md): the tools, and what an agent can and cannot do
- [Tested object stores](docs/object-stores.md), [monitoring](docs/monitoring.md), [access from outside](docs/external-access.md)

`isoctl` is an optional command-line client. CI builds it with every commit on `main`; `isoctl help`
says how to use it.

## Development

The design is in [docs/spec/isotope-v1.md](docs/spec/isotope-v1.md); work is tracked in the Hadron
project `isotope` (tickets `ISO-n`).

    make -j test    # Go and console tests
    make -j lint    # vet, linters, console build, chart, licences

[CLAUDE.md](CLAUDE.md) has the layout, the rules and the workflow.
