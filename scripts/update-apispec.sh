#!/bin/sh
# Regenerate internal/apispec/index.json.gz from Atlassian's published OpenAPI
# specs. Public, unauthenticated downloads from developer.atlassian.com only:
# no credentials are read or sent, and the Jira site is never contacted.
set -eu
cd "$(dirname "$0")/.."
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
base=https://developer.atlassian.com/cloud/jira
curl -fsSL --proto '=https' --max-time 120 -o "$dir/platform.json" "$base/platform/swagger.v3.json"
curl -fsSL --proto '=https' --max-time 120 -o "$dir/agile.json" "$base/software/swagger.v3.json"
go run ./internal/apispec/gen -date "$(date -u +%Y-%m-%d)" -o internal/apispec/index.json.gz "$dir/platform.json" "$dir/agile.json"
