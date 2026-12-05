#!/bin/sh
# Start the xvserve private server (configuration: xvserver.json, created on first start).
cd "$(dirname "$0")" && exec ./xvserve serve -config xvserver.json
