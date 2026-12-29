# Isotope

A self-hosted Postgres control plane. People and agents provision Postgres databases in a
Kubernetes cluster through a web console or an MCP server, and Isotope owns their lifecycle:
credentials, extensions, scaling, backup and restore, upgrades, metrics and deletion. It runs
upstream Postgres with CloudNativePG and uses Catalyst for users and sign-in.

Status: no code yet. Work is tracked in the Hadron project `isotope` (tickets `ISO-n`, spec
`ISO-S1`). ISO-1 adds the scaffolding.
