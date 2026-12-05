#!/bin/sh
# Build the release into dist/:
#   dist/linux, dist/windows  the server (amd64) and its launcher;
#   dist/client               xvredirect for the players: dinput8.dll and
#                             xvredirect.ini, to copy into the game folder.
# Usage: scripts/build.sh [-host ADDRESS] [-port PORT]
# -host and -port set the server in xvredirect.ini (default 127.0.0.1 and
# 32346); players can still edit that file. Needs Go, and clang, lld and
# llvm-dlltool for the DLL.
set -e
cd "$(dirname "$0")/.."
usage() {
	echo "usage: $0 [-host ADDRESS] [-port PORT]" >&2
	exit 2
}
host=127.0.0.1 port=32346
while [ $# -gt 0 ]; do
	[ $# -ge 2 ] || usage
	case $1 in
	-host | --host) host=$2 ;;
	-port | --port) port=$2 ;;
	*) usage ;;
	esac
	shift 2
done
case $host in '' | *[!A-Za-z0-9.-]*)
	echo "invalid host: $host" >&2
	exit 2
	;;
esac
case $port in '' | *[!0-9]*) port=0 ;; esac
if [ "$port" -lt 1 ] || [ "$port" -gt 65535 ]; then
	echo "invalid port" >&2
	exit 2
fi

rm -rf dist
mkdir -p dist/linux dist/windows dist/client
export CGO_ENABLED=0
GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o dist/linux/xvserver ./cmd/xvserver
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o dist/windows/xvserver.exe ./cmd/xvserver
cp scripts/launchers/start-server.sh dist/linux/
chmod +x dist/linux/start-server.sh
sed 's/$/\r/' scripts/launchers/start-server.bat >dist/windows/start-server.bat
cp README.md dist/linux/ && cp README.md dist/windows/

sh xvredirect/build.sh dist/client/dinput8.dll
sed -e "s/^host=.*/host=$host/" -e "s/^port=.*/port=$port/" -e 's/$/\r/' \
	xvredirect/xvredirect.ini >dist/client/xvredirect.ini
echo "Server written to dist/linux and dist/windows"
echo "xvredirect written to dist/client (server $host, port $port)"
