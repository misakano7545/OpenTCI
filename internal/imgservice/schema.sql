CREATE TABLE IF NOT EXISTS directory (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, parent_id TEXT DEFAULT '', created_at TEXT, updated_at TEXT
);
CREATE TABLE IF NOT EXISTS file (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, path TEXT, size INTEGER DEFAULT 0, md5 TEXT DEFAULT '', mime TEXT DEFAULT '', created_at TEXT, updated_at TEXT
);
CREATE TABLE IF NOT EXISTS image (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, file_id TEXT DEFAULT '', disk_id INTEGER DEFAULT 0, description TEXT DEFAULT '', created_at TEXT, updated_at TEXT
);
CREATE TABLE IF NOT EXISTS version (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, description TEXT DEFAULT '', created_at TEXT, updated_at TEXT
);
CREATE TABLE IF NOT EXISTS img_group (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, dir_id TEXT DEFAULT '', created_at TEXT, updated_at TEXT
);
CREATE TABLE IF NOT EXISTS img_group_version (
  id TEXT PRIMARY KEY, img_g_id TEXT NOT NULL, name TEXT DEFAULT '', parent_id TEXT DEFAULT '', version_id TEXT DEFAULT '',
  status TEXT DEFAULT 'ready', is_saved INTEGER DEFAULT 0, share_enabled INTEGER DEFAULT 0, downloading INTEGER DEFAULT 0,
  created_at TEXT, updated_at TEXT
);
CREATE TABLE IF NOT EXISTS img_group_ver_item (
  id INTEGER PRIMARY KEY AUTOINCREMENT, img_gv_id TEXT NOT NULL, image_id TEXT NOT NULL, layer INTEGER DEFAULT 0, order_num INTEGER DEFAULT 0
);
CREATE TABLE IF NOT EXISTS vm (
  name TEXT PRIMARY KEY, image_id TEXT DEFAULT '', status TEXT DEFAULT 'stopped', cpu INTEGER DEFAULT 2, memory INTEGER DEFAULT 2048,
  qemu_pid INTEGER DEFAULT 0, created_at TEXT, updated_at TEXT
);
CREATE TABLE IF NOT EXISTS audit (
  id INTEGER PRIMARY KEY AUTOINCREMENT, action TEXT, detail TEXT, created_at TEXT
);
CREATE TABLE IF NOT EXISTS img_group_operation (
  id INTEGER PRIMARY KEY AUTOINCREMENT, img_g_id TEXT, type TEXT, status TEXT DEFAULT 'running', progress INTEGER DEFAULT 0, message TEXT DEFAULT '', created_at TEXT, updated_at TEXT
);
