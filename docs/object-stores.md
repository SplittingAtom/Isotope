# Tested object stores

<!-- Made by "make test-stores" from test/stores/results.json. Do not edit. -->

Isotope keeps backups in an S3-compatible object store that you bring. It is tested with these.
With each, a database was backed up, restored to a point in time, and its old backups expired, on a
real cluster.

| Object store | Tested on |
|---|---|
| RustFS 1.1.0 | 2026-12-31 |
| SeaweedFS 4.59 | 2026-12-31 |

Not on the list:

- **AWS S3**: not tested yet.

Another store that speaks S3 may work. Isotope tests writing, reading and deleting when you
register it, which does not show that a restore works.
