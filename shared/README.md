# Shared Cross-Client Catalogs

This directory holds canonical configuration catalogs shared between the Go client core (`clients/core`) and the Docker gateway control plane (`clients/docker`).

## Files

- `default-rule-sets.json`: Canonical default rule-set catalog.
  - Mirrored to `clients/core/config/default_rule_sets.json` (embedded via `//go:embed`) and `clients/docker/server/default-rule-sets.json` (bundled inside the Docker build context `clients/docker`).
  - Both Go (`TestDefaultRuleSetsMatchesSharedCatalog`) and Python (`test_default_rule_sets_matches_shared_catalog`) unit tests verify byte-for-byte parity in CI so the copies never drift.
