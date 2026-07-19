import json
import os
from pathlib import Path
import sqlite3
import threading
import time


DEFAULT_DB = Path(__file__).resolve().parent / "cache" / "papers.db"


class PaperRepository:
    def __init__(self, path=None):
        self.path = Path(path or os.getenv("RAG_SQLITE_PATH", DEFAULT_DB))
        self.path.parent.mkdir(parents=True, exist_ok=True)
        self._lock = threading.Lock()
        self._init_schema()

    def _connect(self):
        conn = sqlite3.connect(self.path, timeout=30)
        conn.row_factory = sqlite3.Row
        return conn

    def _init_schema(self):
        with self._connect() as conn:
            conn.executescript(
                """
                CREATE TABLE IF NOT EXISTS papers (
                    id TEXT PRIMARY KEY, title TEXT NOT NULL, authors_json TEXT NOT NULL,
                    doi TEXT NOT NULL, filename TEXT NOT NULL, sha256 TEXT NOT NULL UNIQUE,
                    status TEXT NOT NULL, chunk_count INTEGER NOT NULL DEFAULT 0,
                    created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
                );
                CREATE TABLE IF NOT EXISTS ingest_jobs (
                    id TEXT PRIMARY KEY, filename TEXT NOT NULL, status TEXT NOT NULL,
                    progress INTEGER NOT NULL DEFAULT 0, paper_id TEXT, error TEXT,
                    created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL
                );
                CREATE TABLE IF NOT EXISTS paper_chunks (
                    id TEXT PRIMARY KEY, paper_id TEXT NOT NULL, parent_id TEXT NOT NULL,
                    ordinal INTEGER NOT NULL, section TEXT NOT NULL, content_type TEXT NOT NULL,
                    page_start INTEGER, page_end INTEGER, text TEXT NOT NULL,
                    token_count INTEGER NOT NULL,
                    FOREIGN KEY(paper_id) REFERENCES papers(id)
                );
                CREATE INDEX IF NOT EXISTS idx_chunks_paper ON paper_chunks(paper_id, ordinal);
                """
            )

    def create_job(self, job_id, filename):
        now = int(time.time())
        with self._connect() as conn:
            conn.execute(
                "INSERT INTO ingest_jobs VALUES (?, ?, 'PENDING', 0, NULL, NULL, ?, ?)",
                (job_id, filename, now, now),
            )

    def update_job(self, job_id, status, progress, paper_id=None, error=None):
        with self._connect() as conn:
            conn.execute(
                "UPDATE ingest_jobs SET status=?, progress=?, paper_id=?, error=?, updated_at=? WHERE id=?",
                (status, int(progress), paper_id, error, int(time.time()), job_id),
            )

    def get_job(self, job_id):
        with self._connect() as conn:
            row = conn.execute("SELECT * FROM ingest_jobs WHERE id=?", (job_id,)).fetchone()
        return dict(row) if row else None

    def save_paper(self, paper_id, parsed, filename, sha256, chunks):
        now = int(time.time())
        with self._lock, self._connect() as conn:
            conn.execute(
                """INSERT INTO papers(id,title,authors_json,doi,filename,sha256,status,chunk_count,created_at,updated_at)
                   VALUES(?,?,?,?,?,?,'READY',?,?,?)
                   ON CONFLICT(id) DO UPDATE SET title=excluded.title, authors_json=excluded.authors_json,
                   doi=excluded.doi, filename=excluded.filename, sha256=excluded.sha256,
                   status='READY', chunk_count=excluded.chunk_count, updated_at=excluded.updated_at""",
                (paper_id, parsed.title, json.dumps(parsed.authors, ensure_ascii=False), parsed.doi,
                 filename, sha256, len(chunks), now, now),
            )
            conn.execute("DELETE FROM paper_chunks WHERE paper_id=?", (paper_id,))
            conn.executemany(
                "INSERT INTO paper_chunks VALUES (?,?,?,?,?,?,?,?,?,?)",
                [(c.id, c.paper_id, c.parent_id, c.ordinal, c.section, c.content_type,
                  c.page_start, c.page_end, c.text, c.token_count) for c in chunks],
            )

    def list_papers(self):
        with self._connect() as conn:
            rows = conn.execute("SELECT * FROM papers ORDER BY updated_at DESC").fetchall()
        result = []
        for row in rows:
            item = dict(row)
            item["authors"] = json.loads(item.pop("authors_json"))
            result.append(item)
        return result
