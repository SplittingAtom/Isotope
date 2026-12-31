# Access to databases from outside the cluster

A database can be opened to a list of addresses (R-CONN-7). It then has a name of its own,
`<database>.<project>.<domain>`, and the connection is encrypted by the database itself from end to
end. This is off for each database until somebody switches it on, and not on offer at all until the
installation sets `external.domain`. What that needs is written at `external` in the chart's
`values.yaml`.

## Why TLS passthrough on the shared ingress

The spec left the choice between a load balancer for each database and TLS passthrough. Both were
tried on 2026-12-30 on a throwaway k3s 1.35.12 with one node, the Traefik 3.8.1 and the load
balancer that come with it, two Postgres 18 servers, and two clients with different addresses.

| | Load balancer for each | Passthrough on Traefik |
|---|---|---|
| First database | An allowed client connects; another gets no answer. | The same; another is cut off. |
| Second database | Never gets an address: port 5432 of the node is taken. | Works beside the first, on port 443. |
| Without TLS | For the database to refuse. | Gets no answer: there is no name to go by. |
| Client address | Needs nothing. | Needs `externalTrafficPolicy: Local` on Traefik's service. Without it Traefik saw a node's address and refused everybody. |
| DNS | A record for each database. | One record for all. |

A load balancer for each database works only where addresses are plentiful, and the platform's own
cluster is not such a place. Passthrough is what Isotope does, and there is no switch for the other.

## Worth knowing

- When Traefik cannot see where a client comes from, the access is closed, not open.
- Traefik checks the address when a connection is made. Taking an address off the list, or switching
  the access off, does not end a connection that is there. Revoking the credential does.
- Isotope writes one `IngressRouteTCP` and one `MiddlewareTCP` in the project's namespace. They
  point at the pooled endpoint. With Isotope stopped they keep working.
