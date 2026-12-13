#!/usr/bin/env bash
set -euo pipefail

# The plugin scanner has wall-clock limits that compete with concurrent UI rendering.
plugin=$(go list ./application/plugin)
go test "$plugin" -count=1
go list ./... | grep -Fvx "$plugin" | xargs go test -count=1
