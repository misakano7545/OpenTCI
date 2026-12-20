CREATE TABLE IF NOT EXISTS installation (
  id INTEGER PRIMARY KEY CHECK (id = 1),
  current_release_id TEXT DEFAULT '',
  previous_release_id TEXT DEFAULT '',
  active_task TEXT DEFAULT '',
  updated_at TEXT DEFAULT ''
);
INSERT OR IGNORE INTO installation(id, current_release_id, previous_release_id, active_task, updated_at) VALUES (1, '', '', '', '');
CREATE TABLE IF NOT EXISTS releases (
  id TEXT PRIMARY KEY, version TEXT DEFAULT '', image TEXT DEFAULT '', package_path TEXT DEFAULT '',
  manifest_path TEXT DEFAULT '', created_at TEXT DEFAULT '', previous_id TEXT DEFAULT ''
);
CREATE TABLE IF NOT EXISTS tasks (
  id TEXT PRIMARY KEY, type TEXT DEFAULT 'upgrade', status TEXT DEFAULT 'queued', progress INTEGER DEFAULT 0,
  package_path TEXT DEFAULT '', sha256 TEXT DEFAULT '', size INTEGER DEFAULT 0,
  current_release_id TEXT DEFAULT '', previous_release_id TEXT DEFAULT '', new_release_id TEXT DEFAULT '',
  error TEXT DEFAULT '', created_at TEXT DEFAULT '', updated_at TEXT DEFAULT ''
);
CREATE TABLE IF NOT EXISTS events (
  id INTEGER PRIMARY KEY AUTOINCREMENT, task_id TEXT NOT NULL, seq INTEGER NOT NULL, time TEXT, level TEXT DEFAULT 'info', message TEXT DEFAULT '', detail TEXT DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_events_task ON events(task_id, seq);
CREATE TABLE IF NOT EXISTS logs (
  id INTEGER PRIMARY KEY AUTOINCREMENT, task_id TEXT NOT NULL, seq INTEGER NOT NULL, time TEXT, line TEXT DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_logs_task ON logs(task_id, seq);
