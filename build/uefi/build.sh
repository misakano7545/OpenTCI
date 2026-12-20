#!/bin/bash
# Compile a UEFI application with the host gcc/ld + gnu-efi (ELF -> EFI app).
set -euo pipefail
src="$1"
out="$2"
cc="${EFI_CC:-gcc}"
ld="${EFI_LD:-ld}"
objcopy="${EFI_OBJCOPY:-objcopy}"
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
"$ld" -nostdlib -znocombreloc -T "$lds" -shared -Bsymbolic \
    -o "$out.so" "$crt" "$out.o" -L"$libdir" \
    --start-group "$efi_a" "$gnuefi_a" --end-group
command -v objcopy; objcopy --version | head -1; objcopy --info | grep -i efi | head -3; ls -l "$out.so" || true; file "$out.so" || true
"$objcopy" -j .text -j .sdata -j .data -j .rodata -j .dynamic -j .dynsym \
    -j .rel -j .rela -j '.rel.*' -j '.rela.*' -j .reloc \
    --target efi-app-x86_64 --subsystem=10 "$out.so" "$out"
rm -f "$out.o" "$out.so"
