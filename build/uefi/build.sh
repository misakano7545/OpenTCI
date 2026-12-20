#!/bin/bash
# Compile a freestanding UEFI application with gcc-mingw-w64 + gnu-efi.
set -euo pipefail
src="$1"
out="$2"
cc="${EFI_CC:-x86_64-w64-mingw32-gcc}"
objcopy="${EFI_OBJCOPY:-x86_64-w64-mingw32-objcopy}"
inc="${GNU_EFI_INC:-/usr/include/efi}"
libdir="${GNU_EFI_LIB:-/usr/lib}"

crt="$libdir/crt0-efi-x86_64.o"
lds="$libdir/elf_x86_64_efi.lds"
efi_a="$libdir/libefi.a"
gnuefi_a="$libdir/libgnuefi.a"
for d in "$libdir" /usr/lib /usr/lib/gnuefi; do
    if [ -f "$d/crt0-efi-x86_64.o" ]; then crt="$d/crt0-efi-x86_64.o"; fi
    if [ -f "$d/elf_x86_64_efi.lds" ]; then lds="$d/elf_x86_64_efi.lds"; fi
    if [ -f "$d/libefi.a" ]; then efi_a="$d/libefi.a"; fi
    if [ -f "$d/libgnuefi.a" ]; then gnuefi_a="$d/libgnuefi.a"; fi
done
for f in "$crt" "$lds" "$efi_a" "$gnuefi_a"; do
    [ -f "$f" ] || { echo "gnu-efi file missing: $f" >&2; exit 1; }
done

mkdir -p "$(dirname "$out")"
"$cc" -I"$inc" -I"$inc/x86_64" -DEFI_FUNCTION_WRAPPER -fno-stack-protector \
    -fshort-wchar -fpic -mno-red-zone -O2 -c "$src" -o "$out.o"
"$cc" -shared -Bsymbolic -nostdlib -Wl,-znocombreloc -T "$lds" \
    -o "$out.so" "$out.o" "$crt" \
    -Wl,--start-group "$efi_a" "$gnuefi_a" -Wl,--end-group
"$objcopy" -j .text -j .sdata -j .data -j .rodata -j .dynamic -j .dynsym \
    -j .rel -j .rela -j '.rel.*' -j '.rela.*' -j .reloc \
    --target efi-app-x86_64 --subsystem=10 "$out.so" "$out"
rm -f "$out.o" "$out.so"
