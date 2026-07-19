import argparse
import hashlib
import json
import os
from pathlib import Path
import re

from embeddings import DEFAULT_BGE_DIM, DEFAULT_BGE_MODEL, embedder_from_env
from grobid_client import GrobidClient
from paper_chunker import PaperChunker
from paper_repository import PaperRepository
from qdrant_store import QdrantVectorStore


BASE_DIR = Path(__file__).resolve().parent
DEFAULT_PAPER_DIR = BASE_DIR / "sci_paper"


def iter_pdf_paths(paper_dir=DEFAULT_PAPER_DIR):
    root = Path(paper_dir)
    root.mkdir(parents=True, exist_ok=True)
    yield from sorted(path for path in root.rglob("*.pdf") if path.is_file())


def safe_pdf_filename(filename):
    name = Path(filename or "paper.pdf").name
    stem = re.sub(r"[^A-Za-z0-9._-]+", "_", Path(name).stem).strip("._") or "paper"
    return f"{stem}.pdf"


class PaperIngestor:
    def __init__(self, repository=None, grobid=None, chunker=None, embedder=None, store=None):
        self.repository = repository or PaperRepository()
        self.grobid = grobid or GrobidClient(
            os.getenv("GROBID_URL", "http://127.0.0.1:8070"),
            os.getenv("GROBID_TIMEOUT", "180"),
        )
        self.chunker = chunker or PaperChunker(
            target_tokens=os.getenv("RAG_CHUNK_TARGET_TOKENS", "380"),
            max_tokens=os.getenv("RAG_CHUNK_MAX_TOKENS", "480"),
            overlap_tokens=os.getenv("RAG_CHUNK_OVERLAP_TOKENS", "60"),
        )
        self.embedder = embedder or embedder_from_env(require_real=True)
        self.store = store or QdrantVectorStore(dim=DEFAULT_BGE_DIM)

    def ingest(self, pdf_path, job_id=None):
        path = Path(pdf_path)
        if path.suffix.lower() != ".pdf":
            raise ValueError("only PDF papers are supported")
        data = path.read_bytes()
        if data[:5] != b"%PDF-":
            raise ValueError("invalid PDF file")
        digest = hashlib.sha256(data).hexdigest()
        paper_id = digest[:32]

        if job_id:
            self.repository.update_job(job_id, "PARSING", 15, paper_id=paper_id)
        parsed = self.grobid.process_pdf(path)
        chunks = self.chunker.chunk(paper_id, parsed)
        if not chunks:
            raise ValueError("paper produced no indexable chunks")

        if job_id:
            self.repository.update_job(job_id, "EMBEDDING", 45, paper_id=paper_id)
        vectors = self.embedder.embed_documents([chunk.embedding_text() for chunk in chunks])
        if any(len(vector) != DEFAULT_BGE_DIM for vector in vectors):
            raise RuntimeError(f"all RAG vectors must have {DEFAULT_BGE_DIM} dimensions")

        if job_id:
            self.repository.update_job(job_id, "INDEXING", 80, paper_id=paper_id)
        self.store.replace_paper(paper_id, chunks, vectors)
        self.repository.save_paper(paper_id, parsed, path.name, digest, chunks)
        if job_id:
            self.repository.update_job(job_id, "READY", 100, paper_id=paper_id)
        return {
            "paper_id": paper_id,
            "title": parsed.title,
            "filename": path.name,
            "model": DEFAULT_BGE_MODEL,
            "dimension": DEFAULT_BGE_DIM,
            "chunks": len(chunks),
            "status": "READY",
        }


def main(argv=None):
    parser = argparse.ArgumentParser(description="Ingest PDF SCI papers through GROBID and BGE-M3")
    parser.add_argument("paths", nargs="*", help="PDF paths; defaults to every PDF in sci_paper")
    args = parser.parse_args(argv)
    ingestor = PaperIngestor()
    paths = [Path(item) for item in args.paths] or list(iter_pdf_paths())
    results = [ingestor.ingest(path) for path in paths]
    print(json.dumps(results, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
