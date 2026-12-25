#!/bin/sh
# Proves that the example compiles against the API as it is now.
set -e
cd "$(dirname "$0")"
go generate
go vet .
