// Minimal UEFI guest payload used by the self-test to prove OTCIBOOT chainloaded it.
#include <efi.h>
#include <efilib.h>

static inline void outb(UINT16 port, UINT8 val) { __asm__ volatile("outb %0, %1" : : "a"(val), "Nd"(port)); }
static void serial_puts(const char *s) { while (*s) outb(0x3F8, (UINT8)*s++); }

EFI_STATUS efi_main(EFI_HANDLE ImageHandle, EFI_SYSTEM_TABLE *SystemTable) {
    (void)ImageHandle; (void)SystemTable;
    serial_puts("GUESTOS-OK\n");
    uefi_call_wrapper(gRT->ResetSystem, 4, EfiResetShutdown, EFI_SUCCESS, 0, NULL);
    return EFI_SUCCESS;
}
