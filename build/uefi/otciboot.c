// UEFI application: exposes a QCOW2 guest disk (with backing chain) as an EFI
// block device and chainloads the guest's EFI boot loader from it.
// Boot config: \EFI\OTCI\boot.cfg with image=<path> and optional loader=<path>.
#include <stddef.h>
#include <efi.h>
#include <efilib.h>

#define COM1 0x3F8
#ifndef EFI_BLOCK_IO_PROTOCOL_REVISION
#define EFI_BLOCK_IO_PROTOCOL_REVISION 0x00010000
#endif

static inline void outb(UINT16 port, UINT8 val) { __asm__ volatile("outb %0, %1" : : "a"(val), "Nd"(port)); }
static void serial_puts(const char *s) { while (*s) outb(COM1, (UINT8)*s++); }
static void serial_init(void) {
    outb(COM1 + 1, 0x00); outb(COM1 + 3, 0x80); outb(COM1 + 0, 0x01); outb(COM1 + 1, 0x00);
    outb(COM1 + 3, 0x03); outb(COM1 + 2, 0xC7); outb(COM1 + 4, 0x0B);
}
static void fail(const char *msg) { serial_puts("OTCIBOOT-ERR "); serial_puts(msg); serial_puts("\n"); }

static EFI_GUID gBlockIoGuid = {0x964e5b21,0x6459,0x11d2,{0x8e,0x39,0x00,0xa0,0xc9,0x69,0x72,0x3b}};
static EFI_GUID gDevicePathGuid = {0x09576e91,0x6d3f,0x11d2,{0x8e,0x39,0x00,0xa0,0xc9,0x69,0x72,0x3b}};
static EFI_GUID gSimpleFsGuid = {0x964e5b22,0x6459,0x11d2,{0x8e,0x39,0x00,0xa0,0xc9,0x69,0x72,0x3b}};
static EFI_GUID gLoadedImageGuid = {0x5b1b31a1,0x9562,0x11d2,{0x8e,0x3f,0x00,0xa0,0xc9,0x69,0x72,0x3b}};
static EFI_GUID gVendorGuid = {0x7c3a1b10,0x9e44,0x4f0a,{0xb2,0x51,0x6d,0x3c,0x8e,0x19,0xa4,0x77}};

typedef struct {
    EFI_DEVICE_PATH_PROTOCOL Header;
    EFI_GUID Guid;
} VENDOR_MEDIA_DP;

typedef struct { EFI_DEVICE_PATH_PROTOCOL Header; } END_DP;

#define MAX_BACKING 4

typedef struct QCow {
    EFI_FILE_PROTOCOL *file;
    UINT64 size;
    UINT32 cluster_bits;
    UINT64 cluster_size;
    UINT32 l2_entries;
    UINT32 l1_size;
    UINT64 *l1;
    struct QCow *backing;
    UINT64 cache_off;
    UINT64 *cache_l2;
} QCow;

typedef struct {
    EFI_BLOCK_IO_PROTOCOL blkio;
    EFI_BLOCK_IO_MEDIA media;
    QCow *qcow;
    EFI_HANDLE handle;
    VENDOR_MEDIA_DP dp;
    END_DP end;
    UINT8 *sector;
} BlockCtx;

static UINT32 be32(const UINT8 *p) { return ((UINT32)p[0] << 24) | ((UINT32)p[1] << 16) | ((UINT32)p[2] << 8) | p[3]; }
static UINT64 be64(const UINT8 *p) { return ((UINT64)be32(p) << 32) | be32(p + 4); }

static EFI_STATUS file_at(EFI_FILE_PROTOCOL *f, UINT64 off, void *buf, UINTN len) {
    EFI_STATUS st = uefi_call_wrapper(f->SetPosition, 2, f, off);
    if (EFI_ERROR(st)) return st;
    UINTN want = len;
    st = uefi_call_wrapper(f->Read, 3, f, &want, buf);
    if (EFI_ERROR(st)) return st;
    return want == len ? EFI_SUCCESS : EFI_DEVICE_ERROR;
}

static UINT64 file_size(EFI_FILE_PROTOCOL *f) {
    UINT64 pos = 0;
    uefi_call_wrapper(f->SetPosition, 2, f, 0xFFFFFFFFFFFFFFFFULL);
    uefi_call_wrapper(f->GetPosition, 2, f, &pos);
    uefi_call_wrapper(f->SetPosition, 2, f, 0);
    return pos;
}

static void path_to_ucs2(const char *ascii, CHAR16 *out, UINTN max) {
    UINTN i = 0;
    for (; ascii[i] && i + 1 < max; i++) out[i] = (CHAR16)(UINT8)ascii[i];
    out[i] = 0;
}

// Join a backing file name (ASCII, either absolute "/..." or relative to the
// directory of base) into a UEFI path using backslash separators.
static void join_path(const CHAR16 *base, const char *rel, CHAR16 *out, UINTN max) {
    UINTN n = 0;
    if (rel[0] != '/') {
        UINTN last = 0;
        for (UINTN i = 0; base[i] && n + 1 < max; i++) {
            out[n++] = base[i];
            if (base[i] == L'\\') last = n;
        }
        n = last;
    } else {
        out[n++] = L'\\';
        rel++;
    }
    for (UINTN i = 0; rel[i] && n + 1 < max; i++) out[n++] = rel[i] == '/' ? L'\\' : (CHAR16)(UINT8)rel[i];
    out[n] = 0;
}

static EFI_STATUS qcow_read(QCow *q, UINT64 off, UINT8 *buf, UINTN len);

static QCow *qcow_alloc(void) {
    QCow *q = AllocateZeroPool(sizeof(QCow));
    return q;
}

static EFI_STATUS qcow_open(EFI_FILE_PROTOCOL *root, const CHAR16 *path, QCow **out, int depth) {
    if (depth > MAX_BACKING) return EFI_UNSUPPORTED;
    EFI_FILE_PROTOCOL *f = NULL;
    EFI_STATUS st = uefi_call_wrapper(root->Open, 5, root, &f, (CHAR16 *)path, EFI_FILE_MODE_READ, 0);
    if (EFI_ERROR(st)) return st;
    UINT8 hdr[112];
    st = file_at(f, 0, hdr, sizeof(hdr));
    if (EFI_ERROR(st)) { uefi_call_wrapper(f->Close, 1, f); return st; }
    if (be32(hdr) != 0x514649FB) { uefi_call_wrapper(f->Close, 1, f); fail("not a qcow2 image"); return EFI_UNSUPPORTED; }
    UINT32 version = be32(hdr + 4);
    if (version != 2 && version != 3) { uefi_call_wrapper(f->Close, 1, f); return EFI_UNSUPPORTED; }
    QCow *q = qcow_alloc();
    if (!q) { uefi_call_wrapper(f->Close, 1, f); return EFI_OUT_OF_RESOURCES; }
    q->file = f;
    UINT64 backing_off = be64(hdr + 8);
    UINT32 backing_len = be32(hdr + 16);
    q->cluster_bits = be32(hdr + 20);
    q->size = be64(hdr + 24);
    q->l1_size = be32(hdr + 36);
    UINT64 l1_off = be64(hdr + 40);
    if (q->cluster_bits < 9 || q->cluster_bits > 21 || q->l1_size == 0 || q->l1_size > (1 << 20)) {
        uefi_call_wrapper(f->Close, 1, f); FreePool(q); return EFI_UNSUPPORTED;
    }
    if (version == 3) {
        UINT64 incompat = be64(hdr + 72);
        // reject compressed clusters, external data file, extended L2 entries and corruption
        if (incompat & (2ULL | 4ULL | 8ULL | 16ULL)) {
            uefi_call_wrapper(f->Close, 1, f); FreePool(q); return EFI_UNSUPPORTED;
        }
    }
    q->cluster_size = 1ULL << q->cluster_bits;
    q->l2_entries = q->cluster_size / 8;
    if (backing_off != 0 && backing_len > 0 && backing_len < 1024) {
        char *bname = AllocatePool(backing_len + 1);
        if (bname && !EFI_ERROR(file_at(f, backing_off, bname, backing_len))) {
            bname[backing_len] = 0;
            CHAR16 bpath[512];
            join_path(path, bname, bpath, 512);
            qcow_open(root, bpath, &q->backing, depth + 1);
        }
        if (bname) FreePool(bname);
    }
    UINTN l1_bytes = (UINTN)q->l1_size * 8;
    UINT8 *raw = AllocatePool(l1_bytes);
    q->l1 = AllocatePool(l1_bytes);
    if (!raw || !q->l1) { if (raw) FreePool(raw); uefi_call_wrapper(f->Close, 1, f); FreePool(q); return EFI_OUT_OF_RESOURCES; }
    st = file_at(f, l1_off, raw, l1_bytes);
    if (EFI_ERROR(st)) { FreePool(raw); uefi_call_wrapper(f->Close, 1, f); FreePool(q); return st; }
    for (UINT32 i = 0; i < q->l1_size; i++) q->l1[i] = be64(raw + i * 8) & 0x00FFFFFFFFFFFE00ULL;
    FreePool(raw);
    q->cache_l2 = AllocatePool((UINTN)q->cluster_size);
    if (!q->cache_l2) { FreePool(q->l1); uefi_call_wrapper(f->Close, 1, f); FreePool(q); return EFI_OUT_OF_RESOURCES; }
    q->cache_off = ~0ULL;
    *out = q;
    return EFI_SUCCESS;
}

static EFI_STATUS qcow_read(QCow *q, UINT64 off, UINT8 *buf, UINTN len) {
    UINTN done = 0;
    while (done < len) {
        UINT64 cur = off + done;
        if (cur >= q->size) { ZeroMem(buf + done, len - done); done = len; break; }
        UINT32 cbits = q->cluster_bits;
        UINT64 csize = q->cluster_size;
        UINT32 l2bits = cbits - 3;
        UINT64 in_cluster = cur & (csize - 1);
        UINTN chunk = (UINTN)(csize - in_cluster);
        if (chunk > len - done) chunk = len - done;
        if (cur + chunk > q->size) chunk = (UINTN)(q->size - cur);
        UINT64 l1_idx = cur >> (cbits + l2bits);
        UINT64 *l2 = NULL;
        EFI_STATUS st = EFI_SUCCESS;
        if (l1_idx < q->l1_size && q->l1[l1_idx] != 0) {
            UINT64 l2_off = q->l1[l1_idx];
            if (q->cache_off != l2_off) {
                UINT8 *raw = AllocatePool((UINTN)csize);
                if (!raw) return EFI_OUT_OF_RESOURCES;
                st = file_at(q->file, l2_off, raw, (UINTN)csize);
                if (!EFI_ERROR(st)) {
                    for (UINT32 i = 0; i < q->l2_entries; i++) q->cache_l2[i] = be64(raw + i * 8);
                    q->cache_off = l2_off;
                }
                FreePool(raw);
            }
            if (!EFI_ERROR(st)) l2 = q->cache_l2;
        }
        EFI_STATUS read_st = EFI_ERROR(st) ? st : EFI_NOT_FOUND;
        if (l2) {
            UINT64 entry = l2[(cur >> cbits) & (q->l2_entries - 1)];
            if (entry & (1ULL << 62)) return EFI_UNSUPPORTED;
            UINT64 doff = entry & 0x00FFFFFFFFFFFE00ULL;
            if (doff != 0) {
                read_st = file_at(q->file, doff + in_cluster, buf + done, chunk);
            }
        }
        if (EFI_ERROR(read_st)) {
            if (q->backing) {
                st = qcow_read(q->backing, cur, buf + done, chunk);
                if (EFI_ERROR(st)) return st;
            } else {
                ZeroMem(buf + done, chunk);
            }
        }
        done += chunk;
    }
    return EFI_SUCCESS;
}

static EFI_STATUS EFIAPI blk_reset(EFI_BLOCK_IO_PROTOCOL *this, BOOLEAN extended) {
    return EFI_SUCCESS;
}

static EFI_STATUS EFIAPI blk_read(EFI_BLOCK_IO_PROTOCOL *this, UINT32 mediaId, EFI_LBA lba, UINTN bufSize, void *buf) {
    BlockCtx *ctx = (BlockCtx *)((UINT8 *)this - offsetof(BlockCtx, blkio));
    if (mediaId != ctx->media.MediaId) return EFI_MEDIA_CHANGED;
    if (bufSize == 0) return EFI_SUCCESS;
    if (bufSize % 512) return EFI_BAD_BUFFER_SIZE;
    return qcow_read(ctx->qcow, lba * 512, (UINT8 *)buf, bufSize);
}

static EFI_STATUS EFIAPI blk_write(EFI_BLOCK_IO_PROTOCOL *this, UINT32 mediaId, EFI_LBA lba, UINTN bufSize, void *buf) {
    return EFI_WRITE_PROTECTED;
}

static EFI_STATUS EFIAPI blk_flush(EFI_BLOCK_IO_PROTOCOL *this) {
    return EFI_SUCCESS;
}

static void serial_hex(const char *tag, const UINT8 *b, UINTN n) {
    static const char hexd[] = "0123456789abcdef";
    serial_puts(tag);
    for (UINTN i = 0; i < n; i++) { outb(COM1, hexd[b[i] >> 4]); outb(COM1, hexd[b[i] & 15]); }
    serial_puts("\n");
}

static void serial_path(const char *tag, const CHAR16 *p) {
    serial_puts(tag);
    for (UINTN i = 0; p[i]; i++) outb(COM1, (UINT8)p[i]);
    serial_puts("\n");
}

static void read_cfg(EFI_FILE_PROTOCOL *root, CHAR16 *image, UINTN image_max, CHAR16 *loader, UINTN loader_max) {
    UINT16 tmp[512];
    tmp[0] = 0;
    EFI_FILE_PROTOCOL *f = NULL;
    if (!EFI_ERROR(uefi_call_wrapper(root->Open, 5, root, &f, L"\\EFI\\OTCI\\boot.cfg", EFI_FILE_MODE_READ, 0))) {
        UINTN n = sizeof(tmp) - 2;
        if (!EFI_ERROR(uefi_call_wrapper(f->Read, 3, f, &n, tmp))) {
            tmp[n / 2] = 0;
            CHAR16 *line = tmp;
            while (*line) {
                CHAR16 *eol = line;
                while (*eol && *eol != L'\n' && *eol != L'\r') eol++;
                CHAR16 save = *eol;
                *eol = 0;
                if (line[0] == L'i' && line[1] == L'm' && line[2] == L'a' && line[3] == L'g' && line[4] == L'e' && line[5] == L'=') {
                    UINTN i = 0;
                    for (const CHAR16 *p = line + 6; *p && i + 1 < image_max; p++) image[i++] = *p;
                    image[i] = 0;
                } else if (line[0] == L'l' && line[1] == L'o' && line[2] == L'a' && line[3] == L'd' && line[4] == L'e' && line[5] == L'r' && line[6] == L'=') {
                    UINTN i = 0;
                    for (const CHAR16 *p = line + 7; *p && i + 1 < loader_max; p++) loader[i++] = *p;
                    loader[i] = 0;
                }
                *eol = save;
                line = eol;
                while (*line == L'\r' || *line == L'\n') line++;
            }
        }
        uefi_call_wrapper(f->Close, 1, f);
    }
}


// Locate the SimpleFileSystem installed on our block device or one of its
// partition child handles (all carry our vendor media device path node first).
static EFI_SIMPLE_FILE_SYSTEM_PROTOCOL *find_guest_fs(void) {
    EFI_HANDLE *handles = NULL;
    UINTN count = 0;
    EFI_GUID fsGuid = gSimpleFsGuid;
    EFI_GUID dpGuid = gDevicePathGuid;
    if (EFI_ERROR(uefi_call_wrapper(gBS->LocateHandleBuffer, 5, ByProtocol, &fsGuid, NULL, &count, &handles))) return NULL;
    EFI_SIMPLE_FILE_SYSTEM_PROTOCOL *found = NULL;
    for (UINTN i = 0; i < count && !found; i++) {
        EFI_DEVICE_PATH_PROTOCOL *dp = NULL;
        if (EFI_ERROR(uefi_call_wrapper(gBS->HandleProtocol, 3, handles[i], &dpGuid, (void **)&dp)) || !dp) continue;
        if (dp->Type == 4 && dp->SubType == 10 && dp->Length[0] == sizeof(VENDOR_MEDIA_DP)) {
            VENDOR_MEDIA_DP *v = (VENDOR_MEDIA_DP *)dp;
            if (CompareGuid(&v->Guid, &gVendorGuid)) {
                EFI_SIMPLE_FILE_SYSTEM_PROTOCOL *fs = NULL;
                if (!EFI_ERROR(uefi_call_wrapper(gBS->HandleProtocol, 3, handles[i], &fsGuid, (void **)&fs))) found = fs;
            }
        }
    }
    FreePool(handles);
    return found;
}

EFI_STATUS efi_main(EFI_HANDLE ImageHandle, EFI_SYSTEM_TABLE *SystemTable) {
    serial_init();
    serial_puts("OTCIBOOT-START\n");
    InitializeLib(ImageHandle, SystemTable);

    EFI_LOADED_IMAGE *li = NULL;
    if (EFI_ERROR(uefi_call_wrapper(gBS->HandleProtocol, 3, ImageHandle, &gLoadedImageGuid, (void **)&li)) || !li) {
        fail("no loaded image");
        return EFI_LOAD_ERROR;
    }
    EFI_SIMPLE_FILE_SYSTEM_PROTOCOL *fs = NULL;
    if (EFI_ERROR(uefi_call_wrapper(gBS->HandleProtocol, 3, li->DeviceHandle, &gSimpleFsGuid, (void **)&fs)) || !fs) {
        fail("no simple file system on boot volume");
        return EFI_LOAD_ERROR;
    }
    EFI_FILE_PROTOCOL *root = NULL;
    if (EFI_ERROR(uefi_call_wrapper(fs->OpenVolume, 2, fs, &root)) || !root) {
        fail("cannot open boot volume");
        return EFI_LOAD_ERROR;
    }
    CHAR16 image_path[512], loader_path[512];
    image_path[0] = 0;
    loader_path[0] = 0;
    read_cfg(root, image_path, 512, loader_path, 512);
    if (image_path[0] == 0) {
        CHAR16 def[] = L"\\guest.qcow2";
        for (UINTN i = 0; i < 512 && (image_path[i] = def[i]); i++) {}
    }
    if (loader_path[0] == 0) {
        CHAR16 def[] = L"\\EFI\\BOOT\\BOOTX64.EFI";
        for (UINTN i = 0; i < 512 && (loader_path[i] = def[i]); i++) {}
    }
    serial_path("OTCIBOOT-IMAGE ", image_path);
    serial_path("OTCIBOOT-LOADER ", loader_path);

    BlockCtx *ctx = AllocateZeroPool(sizeof(BlockCtx));
    if (!ctx) { fail("oom"); return EFI_OUT_OF_RESOURCES; }
    EFI_STATUS st = qcow_open(root, image_path, &ctx->qcow, 0);
    if (EFI_ERROR(st)) { fail("cannot open qcow2 image"); return EFI_LOAD_ERROR; }
    ctx->sector = AllocatePool(512);
    st = qcow_read(ctx->qcow, 0, ctx->sector, 512);
    serial_puts("OTCIBOOT-SECTOR0 st="); { char nb[16]; int l = 0; UINTN v = (UINTN)st; if (v == 0) nb[l++] = '0'; while (v) { nb[l++] = '0' + (v % 10); v /= 10; } while (l--) outb(COM1, nb[l]); }
    serial_hex(" sig=", ctx->sector + 510, 2);
    ctx->media.MediaId = 0x4F544349;
    ctx->media.MediaPresent = TRUE;
    ctx->media.LogicalPartition = FALSE;
    ctx->media.ReadOnly = TRUE;
    ctx->media.BlockSize = 512;
    ctx->media.LastBlock = ctx->qcow->size / 512 - 1;
    ctx->blkio.Revision = EFI_BLOCK_IO_PROTOCOL_REVISION;
    ctx->blkio.Media = &ctx->media;
    ctx->blkio.Reset = blk_reset;
    ctx->blkio.ReadBlocks = blk_read;
    ctx->blkio.WriteBlocks = blk_write;
    ctx->blkio.FlushBlocks = blk_flush;
    ctx->dp.Header.Type = 4; // MEDIA_DEVICE_PATH
    ctx->dp.Header.SubType = 10; // MEDIA_VENDOR_DP
    ctx->dp.Header.Length[0] = sizeof(VENDOR_MEDIA_DP);
    ctx->dp.Header.Length[1] = 0;
    ctx->dp.Guid = gVendorGuid;
    ctx->end.Header.Type = 0x7F;
    ctx->end.Header.SubType = 0xFF;
    ctx->end.Header.Length[0] = sizeof(END_DP);
    ctx->end.Header.Length[1] = 0;
    EFI_DEVICE_PATH_PROTOCOL *dp = AllocatePool(sizeof(VENDOR_MEDIA_DP) + sizeof(END_DP));
    CopyMem(dp, &ctx->dp, sizeof(VENDOR_MEDIA_DP));
    CopyMem((UINT8 *)dp + sizeof(VENDOR_MEDIA_DP), &ctx->end, sizeof(END_DP));
    st = uefi_call_wrapper(gBS->InstallMultipleProtocolInterfaces, 5, &ctx->handle, &gBlockIoGuid, &ctx->blkio, &gDevicePathGuid, dp, NULL);
    if (EFI_ERROR(st)) { fail("install block io failed"); return st; }

    EFI_SIMPLE_FILE_SYSTEM_PROTOCOL *guest_fs = NULL;
    for (int i = 0; i < 100 && !guest_fs; i++) {
        uefi_call_wrapper(gBS->ConnectController, 4, ctx->handle, NULL, NULL, TRUE);
        guest_fs = find_guest_fs();
        if (!guest_fs) uefi_call_wrapper(gBS->Stall, 1, 50000);
    }
    if (!guest_fs) {
        EFI_HANDLE *hs = NULL; UINTN cnt = 0; EFI_GUID sg = gSimpleFsGuid;
        uefi_call_wrapper(gBS->LocateHandleBuffer, 5, ByProtocol, &sg, NULL, &cnt, &hs);
        serial_puts("OTCIBOOT-FSCOUNT "); { char nb[16]; int l = 0; UINTN v = cnt; if (v == 0) nb[l++] = '0'; while (v) { nb[l++] = '0' + (v % 10); v /= 10; } while (l--) outb(COM1, nb[l]); }
        serial_puts("\n");
        if (hs) FreePool(hs);
        fail("guest file system not mounted by firmware");
        return EFI_LOAD_ERROR;
    }
    EFI_FILE_PROTOCOL *groot = NULL;
    st = uefi_call_wrapper(guest_fs->OpenVolume, 2, guest_fs, &groot);
    if (EFI_ERROR(st) || !groot) { fail("cannot open guest volume"); return EFI_LOAD_ERROR; }
    EFI_FILE_PROTOCOL *lf = NULL;
    st = uefi_call_wrapper(groot->Open, 5, groot, &lf, loader_path, EFI_FILE_MODE_READ, 0);
    if (EFI_ERROR(st) || !lf) { fail("guest loader not found"); return EFI_LOAD_ERROR; }
    UINT64 lsize = file_size(lf);
    UINT8 *lbuf = AllocatePool((UINTN)lsize);
    if (!lbuf) { fail("oom loader"); return EFI_OUT_OF_RESOURCES; }
    st = file_at(lf, 0, lbuf, (UINTN)lsize);
    uefi_call_wrapper(lf->Close, 1, lf);
    if (EFI_ERROR(st)) { fail("cannot read guest loader"); return st; }

    EFI_DEVICE_PATH_PROTOCOL *file_dp = FileDevicePath(ctx->handle, loader_path);
    EFI_HANDLE child = NULL;
    st = uefi_call_wrapper(gBS->LoadImage, 6, FALSE, ImageHandle, file_dp, lbuf, (UINTN)lsize, &child);
    if (EFI_ERROR(st) || !child) { fail("load image failed"); return EFI_LOAD_ERROR; }
    serial_puts("OTCIBOOT-EXEC\n");
    UINTN exit_size = 0;
    st = uefi_call_wrapper(gBS->StartImage, 3, child, &exit_size, NULL);
    if (EFI_ERROR(st)) { fail("guest loader returned error"); return st; }
    serial_puts("OTCIBOOT-DONE\n");
    return EFI_SUCCESS;
}
