#!/bin/bash
# Compile a freestanding UEFI application with gcc-mingw-w64 + gnu-efi.
set -euo pipefail
src="$1"
out="$2"
cc="${EFI_CC:-x86_64-w64-mingw32-gcc}"
inc="${GNU_EFI_INC:-/usr/include/efi}"
libdir="${GNU_EFI_LIB:-/usr/lib}"

crt="$libdir/crt0-efi-x86_64.o"
for cand in "$libdir/crt0-efi-x86_64.o" "$libdir/gnuefi/crt0-efi-x86_64.o" "/usr/lib/crt0-efi-x86_64.o"; do
    [ -f "$cand" ] && crt="$cand" && break
done
[ -f "$crt" ] || { echo "crt0-efi-x86_64.o not found" >&2; exit 1; }

mkdir -p "$(dirname "$out")"
"$cc" -I"$inc" -I"$inc/x86_64" -DEFI_FUNCTION_WRAPPER -fno-stack-protector \
    -fshort-wchar -fpic -mno-red-zone -O2 -c "$src" -o "$out.o"
"$cc" -shared -Bsymbolic -nostdlib -Wl,-dll -Wl,--subsystem,10 -e efi_main \
    -o "$out" "$out.o" "$crt" -L"$libdir" -lefi -lgnuefi
rm -f "$out.o"
