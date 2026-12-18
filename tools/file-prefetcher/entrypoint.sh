#!/bin/bash

if [[ ! -e "/tmp/fluid-file-prefetcher/status/prefetcher.status" ]]; then
    python3 "$(dirname "$0")/main.py"
fi

exec sleep inf