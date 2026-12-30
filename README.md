# Isotope

A self-hosted Postgres control plane. People and agents provision Postgres databases in a
Kubernetes cluster through a web console or an MCP server, and Isotope owns their lifecycle:
credentials, extensions, scaling, backup and restore, upgrades, metrics and deletion. It runs
upstream Postgres with CloudNativePG and uses Catalyst for users and sign-in.

Status: scaffolding. The binaries start and answer health checks, and do nothing else yet. The
design is in [docs/spec/isotope-v1.md](docs/spec/isotope-v1.md); work is tracked in the Hadron
project `isotope` (tickets `ISO-n`).

    make -j test    # Go and console tests
    make -j lint    # vet, linters, console build, chart, licences

[CLAUDE.md](CLAUDE.md) has the layout, the rules and the workflow.
