#!/usr/bin/env bash
# Does each step of the P1 gate through the API of an installation that is there (ISO-27). It makes
# a project "gate" and an object store "gate", publishes an older minor version for a while, and
# stops Isotope for a minute, so it is for an installation that nobody uses yet.
#
# The environment says where that is:
#   GATE_URL           the address of the API, without a path
#   GATE_KEY           a key of a platform administrator
#   GATE_KUBECTL       a program to call as kubectl
#   GATE_APPS          a namespace for an application, which exists; Isotope takes none that begins
#                      with "iso-", as those are for its projects
#   GATE_SYSTEM        the namespace of Isotope
#   GATE_STORE_URL, GATE_STORE_KEY, GATE_STORE_SECRET
#                      an object store with an empty bucket "backups"
set -euo pipefail
cd "$(dirname "$0")/.."
exec go test -tags gate -count=1 -timeout 90m -v "$@" ./test/gate
