#!/usr/bin/env python3
from functools import lru_cache
import os
from pathlib import Path
import threading
from typing import List, Optional
import uuid

from fastapi import BackgroundTasks, FastAPI, File, HTTPException, UploadFile
from fastapi.middleware.cors import CORSMiddleware
from pydantic import BaseModel, Field

from agent_core import ResearchAgent
from document_ingest import DEFAULT_PAPER_DIR, PaperIngestor, safe_pdf_filename
from embeddings import DEFAULT_BGE_DIM, embedder_from_env
from llm import llm_from_env
from paper_repository import PaperRepository
from qdrant_store import QdrantVectorStore
from reranker import reranker_from_env


MAX_PDF_BYTES = int(os.getenv("RAG_MAX_PDF_BYTES", str(100 * 1024 * 1024)))
INGEST_LOCK = threading.Lock()


class EvidenceRequest(BaseModel):
    question: str = Field(min_length=1, max_length=8000)
    paper_ids: Optional[List[str]] = None
    top_k: int = Field(default=20, ge=1, le=20)
    evidence_top_k: int = Field(default=6, ge=1, le=8)


class AskRequest(BaseModel):
    question: str = Field(min_length=1, max_length=8000)
    paper_ids: Optional[List[str]] = None


class Services:
    def __init__(self):
        self.repository = PaperRepository()
        self.embedder = embedder_from_env(require_real=True)
        self.store = QdrantVectorStore(dim=DEFAULT_BGE_DIM)
        self.reranker = reranker_from_env(require_real=True)
        self.ingestor = PaperIngestor(
            repository=self.repository,
            embedder=self.embedder,
            store=self.store,
        )
        self.agent = ResearchAgent(
            store=self.store,
            embedder=self.embedder,
            reranker=self.reranker,
            llm=llm_from_env(required=False),
        )


@lru_cache(maxsize=1)
def get_services():
    return Services()


def repository():
    return PaperRepository()


def run_ingest(job_id, path):
    repo = repository()
    try:
        # Local model and Qdrant clients are shared. Serialize ingestion to avoid
        # GPU memory spikes and local Qdrant write contention.
        with INGEST_LOCK:
            get_services().ingestor.ingest(path, job_id=job_id)
    except Exception as exc:
        repo.update_job(job_id, "FAILED", 100, error=str(exc)[:2000])


app = FastAPI(title="Research Knowledge Service", version="1.0.0")
app.add_middleware(
    CORSMiddleware,
    allow_origins=[item.strip() for item in os.getenv("RAG_CORS_ORIGINS", "http://localhost:1002").split(",")],
    allow_credentials=True,
    allow_methods=["GET", "POST", "DELETE"],
    allow_headers=["*"],
)


@app.get("/health")
def health():
    return {"status": "ok", "service": "research-knowledge-service"}


@app.get("/v1/papers")
def list_papers():
    return {"papers": repository().list_papers()}


@app.post("/v1/papers", status_code=202)
def upload_paper(background_tasks: BackgroundTasks, file: UploadFile = File(...)):
    if not file.filename or Path(file.filename).suffix.lower() != ".pdf":
        raise HTTPException(status_code=415, detail="only PDF papers are supported")

    DEFAULT_PAPER_DIR.mkdir(parents=True, exist_ok=True)
    job_id = str(uuid.uuid4())
    filename = f"{job_id[:8]}__{safe_pdf_filename(file.filename)}"
    destination = DEFAULT_PAPER_DIR / filename
    size = 0
    with destination.open("wb") as output:
        while True:
            block = file.file.read(1024 * 1024)
            if not block:
                break
            size += len(block)
            if size > MAX_PDF_BYTES:
                output.close()
                destination.unlink(missing_ok=True)
                raise HTTPException(status_code=413, detail="PDF exceeds size limit")
            output.write(block)

    if destination.read_bytes()[:5] != b"%PDF-":
        destination.unlink(missing_ok=True)
        raise HTTPException(status_code=400, detail="invalid PDF file signature")

    repo = repository()
    repo.create_job(job_id, filename)
    background_tasks.add_task(run_ingest, job_id, destination)
    return {"job_id": job_id, "filename": filename, "status": "PENDING"}


@app.get("/v1/ingest-jobs/{job_id}")
def get_ingest_job(job_id: str):
    item = repository().get_job(job_id)
    if not item:
        raise HTTPException(status_code=404, detail="ingest job not found")
    return item


@app.post("/internal/v1/evidence")
def evidence(request: EvidenceRequest):
    return get_services().agent.retrieve(
        request.question,
        paper_ids=request.paper_ids,
        top_k=request.top_k,
        evidence_top_k=request.evidence_top_k,
    )


@app.post("/v1/ask")
def ask(request: AskRequest):
    services = get_services()
    result = services.agent.ask(request.question, paper_ids=request.paper_ids)
    if result["answerable"] and services.agent.llm is None:
        raise HTTPException(status_code=503, detail="DEEPSEEK_API_KEY is not configured")
    return result


def main():
    import uvicorn

    uvicorn.run(
        "server:app",
        host=os.getenv("AGENT_HOST", "0.0.0.0"),
        port=int(os.getenv("AGENT_PORT", "8090")),
        reload=False,
    )


if __name__ == "__main__":
    main()
