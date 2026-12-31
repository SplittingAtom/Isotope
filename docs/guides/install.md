# Install Isotope

For whoever runs the Kubernetes cluster. This is the only guide with commands: after the
installation, everything is done in the console or by an agent.

## What it needs

| | |
|---|---|
| Kubernetes | 1.35 or later. |
| Storage | A default storage class that lets volumes grow (`allowVolumeExpansion: true`). Databases use the default one. |
| Object store | S3-compatible, with a bucket for backups. [These are tested](../object-stores.md). You register it in the console after the installation. |
| Prometheus | One that Isotope can ask. For dashboards and alerts it has to be run by the Prometheus Operator. |
| Ingress | A controller that serves TLS, and a certificate for Isotope's address. |
| Catalyst | In the same cluster, with version 1 of its introspection contract. It is the only way to sign in. |
| CloudNativePG | Nothing, or version 1.31. The chart brings it where it is missing. |
| Network | One that enforces network policies. Without that, databases are open to every pod in the cluster, and only their passwords guard them. |
| Helm | 3.18 or later, to see what the check below says. |

## Before you begin

**In Catalyst**, a super admin does this:

1. Registers Isotope as an OAuth client and as a resource, both for its public address. The return
   address is the public address with `/api/auth/callback` after it. The client id goes into the
   values below.
2. Creates a service account that may read the directory, and a key for it. Isotope uses it to find
   out that somebody has left.
3. Puts the first platform administrators into the group **Isotope Administrators**. A super admin
   of Catalyst has to be in it too.

**In the cluster**, make Isotope's namespace and give it that key and the certificate:

```bash
kubectl create namespace isotope-system
kubectl -n isotope-system create secret generic catalyst --from-file=directory-key=./directory-key
kubectl -n isotope-system create secret tls isotope-tls --cert=isotope.crt --key=isotope.key
```

Then write `values.yaml`:

```yaml
image:
  tag: ""             # The commit on main to install.
publicURL: https://isotope.example.com
catalyst:
  url: http://catalyst.example.svc:8000    # As pods reach it.
  publicURL: https://catalyst.example.com  # As browsers reach it.
  consoleClientID: your-client-id
  directoryKeySecret: {name: catalyst}
ingress:
  enabled: true
  className: traefik
  tlsSecret: isotope-tls
monitoring:
  enabled: true
  prometheusURL: http://prometheus.monitoring.svc:9090
  namespace: monitoring
```

The chart's own [values.yaml](../../charts/isotope/values.yaml) explains every setting. Where the
cluster needs a password to pull the images, name its Secret in `imagePullSecrets`.

## Install

From a copy of this repository:

```bash
helm upgrade --install isotope charts/isotope -n isotope-system -f values.yaml --wait --timeout 10m
```

**The check.** The chart first looks for what is missing in the cluster and in your values, and
refuses to install while something is. It names everything at once, with what to do about each. A Job
then asks Catalyst and Prometheus from inside the cluster. Until that has passed, nothing else is
made.

It cannot see everything. You find out later, or have to look yourself, whether:

- the network enforces network policies;
- Isotope is registered in Catalyst with the right return address, which the first sign-in shows;
- the object store works, which is tested when you register it in the console.

**The first start** takes a few minutes, as Isotope makes its history database first. Then open the
public address and sign in. An administrator is taken to **Set up Isotope**; the [administrator's
guide](administer.md) goes on from there.

### If CloudNativePG is there already

At version 1.31, Isotope uses it. Set `cloudnative-pg.enabled` to `false`. The backup plugin has to
be in the same namespace as the operator: set `plugin-barman-cloud.namespaceOverride` to that
namespace, or `plugin-barman-cloud.enabled` to `false` if the plugin is there too. Another version
is refused.

### Dashboards and alerts

With `monitoring.enabled`, the chart adds two Grafana dashboards and the alert rules, and Prometheus
scrapes every database. If your Prometheus looks only in namespaces with a label, set that label in
`monitoring.namespaceLabels` for the databases, and put it on Isotope's own namespace yourself.
[Monitoring](../monitoring.md) has the details.

### Access to databases from outside the cluster

This is not on offer until `external.domain` is set. It needs Traefik, a DNS entry for every name
below the domain (`*.db.example.com`), and `externalTrafficPolicy: Local` on Traefik's service, so
that it sees where a client comes from. Otherwise it refuses everybody. [Access from
outside](../external-access.md) says why.

## Upgrade Isotope

Set `image.tag` to the new commit, take the chart from the same commit, and run the same command.
Databases keep serving meanwhile. An upgrade does not wait for Catalyst or Prometheus.

A new version of the backup plugin restarts databases. That happens in the maintenance window of
each, and not with the upgrade.

## Uninstall

`helm uninstall` leaves the databases, the history database and the resource definitions. If the
chart brought CloudNativePG, that goes: databases then serve, and neither fail over nor back up
until an operator is installed again.

## Worth knowing

- **The history database is not backed up.** It has the audit trail and finished operations.
  Databases do not depend on it.
- **If Isotope is down**, databases serve, fail over and back up as before. Nobody can create or
  change one until it is back.
- **If Catalyst is down**, nobody gets into Isotope. Databases do not notice.
