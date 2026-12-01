#!/usr/bin/env bash
#MISE description="Run fasit with hot reload (air)"
#MISE depends=["docker-compose"]
set -euo pipefail

cd "$(dirname "$0")/../.."

export FASIT_FAKE_NAISD=true
# Seed orphaned Helm releases (installed, but no matching active assignment)
# so both the feature overview (single + batch uninstall) and environment Helm
# Releases tabs show realistic cleanup flows locally. Format: tenant/env/release.
export FASIT_FAKE_NAISD_ORPHAN_RELEASES="acme/dev/metrics-collector,acme/dev/legacy-notifier,globex/dev/legacy-notifier,globex/prod/unmanaged-chart"
air \
  --build.cmd "go build -o ./tmp/main ./cmd/fasit" \
  --build.bin "./tmp/main" \
  --build.include_ext "go,css,js" \
  --build.exclude_dir "tmp,charts,integration_tests,schema,node_modules,.git"
