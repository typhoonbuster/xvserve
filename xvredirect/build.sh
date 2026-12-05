#!/bin/sh
# Build xvredirect (32-bit Windows DLL) with clang and lld, without any C
# runtime or Windows SDK. Usage: build.sh [output] (default: xvredirect.dll
# next to this script). Needs clang, lld and llvm-dlltool.
set -e
dir=$(cd "$(dirname "$0")" && pwd)
out=${1:-$dir/xvredirect.dll}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
for lib in kernel32 user32; do
	llvm-dlltool -m i386 -k -d "$dir/$lib.def" -l "$tmp/$lib.lib"
done
clang --target=i686-pc-windows-msvc -std=c11 -O2 -Wall -Wextra -Werror \
	-ffreestanding -fno-builtin -fno-stack-protector -fno-asynchronous-unwind-tables \
	-c "$dir/xvredirect.c" -o "$tmp/xvredirect.obj"
lld-link /nologo /dll /entry:DllMain /subsystem:windows /machine:x86 /nodefaultlib \
	/def:"$dir/xvredirect.def" /noimplib /brepro /opt:ref /opt:icf \
	/out:"$tmp/xvredirect.dll" "$tmp/xvredirect.obj" "$tmp/kernel32.lib" "$tmp/user32.lib"
cp "$tmp/xvredirect.dll" "$out"
