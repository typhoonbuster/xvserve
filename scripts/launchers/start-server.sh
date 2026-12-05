#!/bin/sh
# Start the xvserver private server (configuration: xvserver.json, created on first start).
cd "$(dirname "$0")" && exec ./xvserver serve -config xvserver.json
