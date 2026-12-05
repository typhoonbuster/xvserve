#!/bin/sh
# Check xvredirect under Wine with two small programs that make the game's
# network calls (wine-test.c): one loads it as an ASI plugin, the other
# imports it as dinput8.dll. Needs clang, lld, llvm-dlltool and wine. Uses a
# throw-away Wine prefix and shows no window.
set -e
dir=$(cd "$(dirname "$0")" && pwd)
tmp=$(mktemp -d)
own_prefix=
cleanup() {
	[ -n "$own_prefix" ] && WINEPREFIX="$own_prefix" wineserver -k 2>/dev/null
	rm -rf "$tmp"
}
trap cleanup EXIT
cd "$tmp"
sh "$dir/build.sh" "$tmp/xvredirect.dll" >/dev/null

cat >ws2_32.def <<'EOF'
LIBRARY WS2_32.dll
EXPORTS
	bind@12 @2 NONAME
	closesocket@4 @3 NONAME
	connect@12 @4 NONAME
	getpeername@12 @5 NONAME
	listen@8 @13 NONAME
	socket@12 @23 NONAME
	gethostbyname@4 @52 NONAME
	WSAStartup@8 @115 NONAME
EOF
printf 'LIBRARY KERNEL32.dll\nEXPORTS\n\tGetStdHandle@4\n\tWriteFile@20\n\tExitProcess@4\n\tLoadLibraryA@4\n\tGetModuleHandleA@4\n\tSleep@4\n' >k32.def
printf 'LIBRARY USER32.dll\nEXPORTS\n\tCreateWindowExA@48\n' >u32.def
printf 'LIBRARY DINPUT8.dll\nEXPORTS\n\tDirectInput8Create@20\n' >dinput8.def
for d in ws2_32 k32 u32 dinput8; do llvm-dlltool -m i386 -k -d $d.def -l $d.lib; done

game_port=39443 server_port=39444
cflags="--target=i686-pc-windows-msvc -O1 -ffreestanding -fno-builtin -fno-stack-protector -DGAME_PORT=$game_port -DSERVER_PORT=$server_port"
mkdir asi dll
clang $cflags -c "$dir/wine-test.c" -o asi.obj
clang $cflags -DMODE_DLL -c "$dir/wine-test.c" -o dll.obj
lld-link /nologo /entry:start /subsystem:console /nodefaultlib /out:asi/test.exe asi.obj ws2_32.lib k32.lib u32.lib
lld-link /nologo /entry:start /subsystem:console /nodefaultlib /out:dll/test.exe dll.obj ws2_32.lib k32.lib u32.lib dinput8.lib
cp xvredirect.dll asi/xvredirect.asi
cp xvredirect.dll dll/dinput8.dll
# [game] replaces the game's own server name and port with test values.
for d in asi dll; do
	printf '[server]\r\nhost=127.0.0.1\r\nport=%s\r\n[game]\r\nnames=game-a.example, game-b.example\r\nport=%s\r\n' \
		$server_port $game_port >$d/xvredirect.ini
done

# A throw-away prefix with Wine's null display driver: windows exist but are
# never shown.
own_prefix="$tmp/prefix"
export WINEPREFIX="$own_prefix" WINEDEBUG=-all WINEDLLOVERRIDES="mscoree,mshtml=;dinput8=n,b"
unset DISPLAY WAYLAND_DISPLAY
wine reg add 'HKCU\Software\Wine\Drivers' /v Graphics /d null /f >/dev/null 2>&1
wineserver -k # the desktop process starts again with that driver
status=0
for d in asi dll; do
	out=$(cd $d && wine ./test.exe 2>/dev/null) || status=1
	printf '%s\n' "$out" | grep -E '^(ok|FAIL) ' || status=1
	printf '%s\n' "$out" | grep -q '^FAIL' && status=1
done
if [ $status = 0 ]; then
	echo "xvredirect: all checks passed"
else
	echo "xvredirect: FAILED"
	exit 1
fi
