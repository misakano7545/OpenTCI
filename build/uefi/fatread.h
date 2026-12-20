// Minimal FAT16/FAT32 reader (8.3 names) reading from a QCow image.
// Used to load the guest EFI boot loader without relying on firmware FAT drivers.
#ifndef OTCI_FATREAD_H
#define OTCI_FATREAD_H

static UINT16 le16(const UINT8 *p) { return (UINT16)(p[0] | ((UINT16)p[1] << 8)); }
static UINT32 le32(const UINT8 *p) { return (UINT32)p[0] | ((UINT32)p[1] << 8) | ((UINT32)p[2] << 16) | ((UINT32)p[3] << 24); }

typedef struct {
    QCow *q;
    UINT64 base;       // byte offset of the filesystem (partition start or 0)
    UINT32 bps;
    UINT32 spc;
    UINT32 fat_start;  // in sectors relative to base
    UINT32 fat_size;
    UINT32 root_start;
    UINT32 root_sectors;
    UINT32 root_entries;
    UINT32 root_cluster;
    UINT32 data_start;
    UINT32 nfats;
    int fat32;
} FatFs;

static int fat_read_bytes(FatFs *fs, UINT64 off, UINT8 *buf, UINTN len) {
    return !EFI_ERROR(qcow_read(fs->q, fs->base + off, buf, len));
}

static UINT32 fat_next_cluster(FatFs *fs, UINT32 cl) {
    UINT8 b[4];
    if (fs->fat32) {
        UINT64 off = (UINT64)fs->fat_start * fs->bps + (UINT64)cl * 4;
        if (!fat_read_bytes(fs, off, b, 4)) return 0;
        return le32(b) & 0x0FFFFFFF;
    }
    UINT64 off = (UINT64)fs->fat_start * fs->bps + (UINT64)cl * 2;
    if (!fat_read_bytes(fs, off, b, 2)) return 0;
    return le16(b);
}

static int fat_eof(FatFs *fs, UINT32 cl) {
    return fs->fat32 ? cl >= 0x0FFFFFF8 : cl >= 0xFFF8;
}

static UINT32 fat_cluster_offset(FatFs *fs, UINT32 cl) {
    return (UINT64)(fs->data_start + (cl - 2) * fs->spc) * fs->bps;
}

static void fat_83(const char *name, UINT8 out[11]) {
    for (int i = 0; i < 11; i++) out[i] = ' ';
    const char *dot = NULL;
    for (const char *p = name; *p; p++) if (*p == '.') { dot = p; break; }
    UINTN base_len = dot ? (UINTN)(dot - name) : 0;
    if (base_len == 0) { base_len = 0; while (name[base_len] && base_len < 8) base_len++; }
    for (UINTN i = 0; i < base_len && i < 8; i++) {
        char c = name[i];
        out[i] = (c >= 'a' && c <= 'z') ? (UINT8)(c - 32) : (UINT8)c;
    }
    if (dot) {
        for (UINTN i = 0; i < 3 && dot[1 + i]; i++) {
            char c = dot[1 + i];
            out[8 + i] = (c >= 'a' && c <= 'z') ? (UINT8)(c - 32) : (UINT8)c;
        }
    }
}

// Scan one directory buffer for name83; returns 1 found, 0 not found, -1 end marker.
static int fat_scan_buf(const UINT8 *buf, UINTN len, const UINT8 name83[11], UINT32 *cl_out, UINT32 *size_out, UINT8 *attr_out) {
    for (UINTN off = 0; off + 32 <= len; off += 32) {
        const UINT8 *e = buf + off;
        if (e[0] == 0x00) return -1;
        if (e[0] == 0xE5) continue;
        UINT8 attr = e[11];
        if (attr == 0x0F) continue;
        if (CompareMem(e, name83, 11) == 0) {
            *cl_out = le16(e + 26) | ((UINT32)le16(e + 20) << 16);
            *size_out = le32(e + 28);
            if (attr_out) *attr_out = attr;
            return 1;
        }
    }
    return 0;
}

// Find a directory entry inside directory cluster dir_cluster (0 = fixed root).
static int fat_find(FatFs *fs, UINT32 dir_cluster, const UINT8 name83[11], UINT32 *cl_out, UINT32 *size_out, UINT8 *attr_out) {
    if (dir_cluster == 0 && !fs->fat32) {
        UINTN bytes = (UINTN)fs->root_sectors * fs->bps;
        UINT8 *buf = AllocatePool(bytes);
        if (!buf) return 0;
        int found = 0;
        if (fat_read_bytes(fs, (UINT64)fs->root_start * fs->bps, buf, bytes)) {
            found = fat_scan_buf(buf, bytes, name83, cl_out, size_out, attr_out) == 1;
        }
        FreePool(buf);
        return found;
    }
    UINT32 cl = (dir_cluster == 0) ? fs->root_cluster : dir_cluster;
    UINTN cbytes = (UINTN)fs->spc * fs->bps;
    UINT8 *buf = AllocatePool(cbytes);
    if (!buf) return 0;
    int found = 0;
    for (int guard = 0; guard < 65536 && cl >= 2 && !fat_eof(fs, cl); guard++) {
        if (!fat_read_bytes(fs, fat_cluster_offset(fs, cl), buf, cbytes)) break;
        int r = fat_scan_buf(buf, cbytes, name83, cl_out, size_out, attr_out);
        if (r == 1) { found = 1; break; }
        if (r == -1) break;
        cl = fat_next_cluster(fs, cl);
    }
    FreePool(buf);
    return found;
}

static int fat_mount(QCow *q, FatFs *fs) {
    ZeroMem(fs, sizeof(*fs));
    fs->q = q;
    UINT8 sec[512];
    if (EFI_ERROR(qcow_read(q, 0, sec, 512))) return 0;
    UINT64 part_off = 0;
    int is_fat_bpb = (sec[0] == 0xEB || sec[0] == 0xE9) && le16(sec + 11) == 512;
    if (!is_fat_bpb) {
        if (sec[510] != 0x55 || sec[511] != 0xAA) return 0;
        UINT32 start = le32(sec + 446 + 8);
        UINT8 type = sec[446 + 4];
        if (type == 0 || start == 0) return 0;
        part_off = (UINT64)start * 512;
        if (EFI_ERROR(qcow_read(q, part_off, sec, 512))) return 0;
    }
    fs->base = part_off;
    fs->bps = le16(sec + 11);
    fs->spc = sec[13];
    fs->nfats = sec[16];
    UINT32 reserved = le16(sec + 14);
    fs->root_entries = le16(sec + 17);
    UINT32 fat16 = le16(sec + 22);
    UINT32 fat32 = le32(sec + 36);
    fs->fat32 = (fat16 == 0);
    fs->fat_size = fs->fat32 ? fat32 : fat16;
    fs->fat_start = reserved;
    fs->root_sectors = ((fs->root_entries * 32) + fs->bps - 1) / fs->bps;
    fs->root_start = reserved + fs->nfats * fs->fat_size;
    fs->data_start = fs->root_start + fs->root_sectors;
    fs->root_cluster = fs->fat32 ? le32(sec + 44) : 0;
    if (fs->bps < 512 || fs->bps > 4096 || fs->spc == 0 || fs->fat_size == 0) return 0;
    return 1;
}

static int fat_load_file(FatFs *fs, const CHAR16 *path, UINT8 **out, UINT64 *out_size) {
    const CHAR16 *p = path;
    if (*p == L'\\' || *p == L'/') p++;
    UINT32 dir = fs->fat32 ? fs->root_cluster : 0;
    CHAR16 seg[64];
    UINT8 buf8[128];
    while (*p) {
        UINTN n = 0;
        while (*p && *p != L'\\' && *p != L'/' && n + 1 < 64) {
            seg[n++] = *p++;
            if (n < 128) buf8[n - 1] = (UINT8)(*p == 0 ? 0 : 0);
        }
        // capture ASCII of segment
        UINTN ascii_n = 0;
        for (UINTN i = 0; i < n && ascii_n < 127; i++) buf8[ascii_n++] = (UINT8)seg[i];
        buf8[ascii_n] = 0;
        while (*p == L'\\' || *p == L'/') p++;
        int last = (*p == 0);
        UINT8 name83[11];
        fat_83((const char *)buf8, name83);
        UINT32 cl = 0, size = 0;
        UINT8 attr = 0;
        if (!fat_find(fs, dir, name83, &cl, &size, &attr)) return 0;
        if (last) {
            if (attr & 0x10) return 0;
            UINT8 *data = AllocatePool(size ? size : 1);
            if (!data) return 0;
            UINT32 done = 0;
            UINTN cbytes = (UINTN)fs->spc * fs->bps;
            UINT8 *cbuf = AllocatePool(cbytes);
            if (!cbuf) { FreePool(data); return 0; }
            if (size == 0) { FreePool(cbuf); *out = data; *out_size = 0; return 1; }
            while (done < size && cl >= 2 && !fat_eof(fs, cl)) {
                if (!fat_read_bytes(fs, fat_cluster_offset(fs, cl), cbuf, cbytes)) { FreePool(cbuf); FreePool(data); return 0; }
                UINT32 take = size - done;
                if (take > cbytes) take = (UINT32)cbytes;
                for (UINT32 i = 0; i < take; i++) data[done + i] = cbuf[i];
                done += take;
                cl = fat_next_cluster(fs, cl);
            }
            FreePool(cbuf);
            if (done != size) { FreePool(data); return 0; }
            *out = data;
            *out_size = size;
            return 1;
        }
        if (!(attr & 0x10)) return 0;
        dir = cl;
    }
    return 0;
}

#endif
