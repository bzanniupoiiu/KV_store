#!/usr/bin/env python3
import json
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from agent_core import KnowledgeAgent, KnowledgeChunker, LineBreakChunker
from embeddings import embedder_from_env
from local_vector_store import LocalVectorStore
from llm import llm_from_env


def make_chunker():
    mode = os.getenv("AGENT_CHUNK_MODE", "linebreak").strip().lower()
    if mode in ("fixed", "fixed-size", "size"):
        return KnowledgeChunker(
            chunk_size=int(os.getenv("AGENT_CHUNK_SIZE", "800")),
            overlap=int(os.getenv("AGENT_CHUNK_OVERLAP", "120")),
        )
    if mode in ("linebreak", "newline", "paragraph"):
        return LineBreakChunker(
            min_chars=int(os.getenv("AGENT_LINE_CHUNK_MIN_CHARS", "300")),
            max_chars=int(os.getenv("AGENT_LINE_CHUNK_MAX_CHARS", "1200")),
        )
    raise ValueError("AGENT_CHUNK_MODE must be linebreak or fixed")


def make_agent():
    embedder = embedder_from_env()
    embed_document = getattr(embedder, "embed_document", embedder.embed)
    dim = len(embed_document("dimension probe"))
    store = LocalVectorStore(dim=dim)
    chunker = make_chunker()
    return KnowledgeAgent(store=store, embedder=embedder, llm=llm_from_env(), chunker=chunker)


AGENT = make_agent()


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/health":
            self._json(200, {"status": "ok"})
            return
        self._json(404, {"error": "not found"})

    def do_POST(self):
        try:
            payload = self._read_json()
            if self.path == "/ingest":
                result = AGENT.ingest(
                    doc_id=payload["id"],
                    text=payload["text"],
                    metadata=payload.get("metadata") or {},
                )
                self._json(200, result)
                return

            if self.path == "/ask":
                result = AGENT.ask(
                    question=payload["question"],
                    top_k=int(payload.get("top_k", 5)),
                    threshold=float(payload.get("threshold", 0.2)),
                )
                self._json(200, result)
                return

            self._json(404, {"error": "not found"})
        except Exception as exc:
            self._json(500, {"error": str(exc)})

    def _read_json(self):
        length = int(self.headers.get("Content-Length", "0"))
        data = self.rfile.read(length)
        return json.loads(data.decode("utf-8"))

    def _json(self, status, payload):
        body = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, fmt, *args):
        if os.getenv("AGENT_ACCESS_LOG", "0") == "1":
            super().log_message(fmt, *args)


def main():
    host = os.getenv("AGENT_HOST", "0.0.0.0")
    port = int(os.getenv("AGENT_PORT", "8090"))
    server = ThreadingHTTPServer((host, port), Handler)
    print(f"knowledge-agent listening on {host}:{port}")
    server.serve_forever()


if __name__ == "__main__":
    main()
