import argparse
import json
import os
import re
import shutil
import subprocess
from html.parser import HTMLParser
from pathlib import Path

from agent_core import KnowledgeAgent, LineBreakChunker
from embeddings import DEFAULT_BGE_DIM, DEFAULT_BGE_MODEL, embedder_from_env
from local_vector_store import LocalVectorStore
from llm import llm_from_env


DEFAULT_DOCS_DIR = "/home/raoyipeng/ai-chat/knowledge-agent/docs"
SUPPORTED_EXTENSIONS = {".pdf", ".html", ".htm", ".json", ".txt", ".md"}
EXCLUDED_FILENAMES = {"sources_manifest.json"}


class _PlainTextHTMLParser(HTMLParser):
    """Small stdlib HTML-to-text extractor for documentation pages."""

    BLOCK_TAGS = {
        "address", "article", "aside", "blockquote", "br", "dd", "div",
        "dl", "dt", "fieldset", "figcaption", "figure", "footer", "form",
        "h1", "h2", "h3", "h4", "h5", "h6", "header", "hr", "li", "main",
        "nav", "ol", "p", "pre", "section", "table", "td", "th", "tr", "ul",
    }

    def __init__(self):
        super().__init__()
        self._parts = []
        self._skip_depth = 0

    def handle_starttag(self, tag, attrs):
        tag = tag.lower()
        if tag in ("script", "style"):
            self._skip_depth += 1
            return
        if tag in self.BLOCK_TAGS:
            self._parts.append("\n")

    def handle_endtag(self, tag):
        tag = tag.lower()
        if tag in ("script", "style") and self._skip_depth:
            self._skip_depth -= 1
            return
        if tag in self.BLOCK_TAGS:
            self._parts.append("\n")

    def handle_data(self, data):
        if self._skip_depth:
            return
        text = re.sub(r"\s+", " ", data).strip()
        if text:
            self._parts.append(text)

    def text(self):
        lines = []
        for line in "".join(self._parts).splitlines():
            line = re.sub(r"\s+", " ", line).strip()
            if line:
                lines.append(line)
        return "\n".join(lines)


def iter_document_paths(docs_dir=DEFAULT_DOCS_DIR):
    root = Path(docs_dir)
    if not root.exists():
        return

    for path in sorted(root.rglob("*")):
        if not path.is_file():
            continue
        if path.name.startswith(".") or path.name in EXCLUDED_FILENAMES:
            continue
        if path.suffix.lower() in SUPPORTED_EXTENSIONS:
            yield path


def extract_text_from_path(path):
    path = Path(path)
    suffix = path.suffix.lower()
    if suffix == ".pdf":
        return extract_text_from_pdf(path)
    if suffix in (".html", ".htm"):
        return extract_text_from_html(path)
    if suffix == ".json":
        return extract_text_from_json(path)
    if suffix in (".txt", ".md"):
        return path.read_text(encoding="utf-8", errors="replace").strip()
    raise ValueError(f"unsupported document type: {path}")


def extract_text_from_pdf(path):
    """Extract PDF text as UTF-8.

    Poppler's pdftotext is preferred because it is already available on the VM
    and handles large technical manuals well. pypdf is a fallback for machines
    that do not have Poppler installed.
    """

    pdftotext = shutil.which("pdftotext")
    if pdftotext:
        result = subprocess.run(
            [pdftotext, "-layout", "-enc", "UTF-8", str(path), "-"],
            check=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            encoding="utf-8",
            errors="replace",
        )
        return result.stdout.strip()

    try:
        from pypdf import PdfReader
    except ImportError as exc:
        raise RuntimeError("PDF extraction requires pdftotext or pypdf") from exc

    reader = PdfReader(str(path))
    pages = []
    for page in reader.pages:
        pages.append(page.extract_text() or "")
    return "\n".join(pages).strip()


def extract_text_from_html(path):
    parser = _PlainTextHTMLParser()
    parser.feed(Path(path).read_text(encoding="utf-8", errors="replace"))
    return parser.text()


def extract_text_from_json(path):
    data = json.loads(Path(path).read_text(encoding="utf-8", errors="replace"))
    return json.dumps(data, ensure_ascii=False, indent=2, sort_keys=True)


def make_doc_id(path, docs_dir=DEFAULT_DOCS_DIR):
    root = Path(docs_dir)
    path = Path(path)
    try:
        rel = path.relative_to(root)
    except ValueError:
        rel = path.name
    rel_text = rel.as_posix() if hasattr(rel, "as_posix") else str(rel)
    safe = re.sub(r"[^A-Za-z0-9._-]+", "_", rel_text)
    safe = safe.strip("._-")
    return safe or path.stem


def build_ingest_agent(
    index_path=None,
    chunker=None,
):
    """Build an Agent that writes real BGE-small-zh-v1.5 vectors locally.

    The RAG knowledge base is an independent vector cache owned by
    knowledge-agent. AICacheDB is used by ai-chat-service for semantic answer
    reuse, not for storing imported PDF/HTML/JSON document chunks.
    """

    os.environ.setdefault("AGENT_EMBEDDING_MODEL", DEFAULT_BGE_MODEL)
    if not os.getenv("AGENT_EMBEDDING_URL"):
        os.environ.setdefault("AGENT_EMBEDDING_BACKEND", "flagembedding")

    embedder = embedder_from_env(require_real=True)
    embed_document = getattr(embedder, "embed_document", embedder.embed)
    probe = embed_document("dimension probe")
    if len(probe) != DEFAULT_BGE_DIM:
        raise RuntimeError(
            f"embedding dimension mismatch: got={len(probe)} expected={DEFAULT_BGE_DIM}. "
            f"Use {DEFAULT_BGE_MODEL} before writing vectors into the RAG index."
        )

    store = LocalVectorStore(path=index_path, dim=DEFAULT_BGE_DIM)
    return KnowledgeAgent(
        store=store,
        embedder=embedder,
        llm=llm_from_env(),
        chunker=chunker or LineBreakChunker(
            min_chars=int(os.getenv("AGENT_LINE_CHUNK_MIN_CHARS", "300")),
            max_chars=int(os.getenv("AGENT_LINE_CHUNK_MAX_CHARS", "1200")),
        ),
    )


def ingest_documents(agent, docs_dir=DEFAULT_DOCS_DIR, continue_on_error=False):
    docs_dir = Path(docs_dir)
    summary = {
        "docs_dir": str(docs_dir),
        "model": DEFAULT_BGE_MODEL,
        "dim": DEFAULT_BGE_DIM,
        "files": 0,
        "chunks": 0,
        "skipped": 0,
        "errors": [],
    }

    for path in iter_document_paths(docs_dir):
        try:
            text = extract_text_from_path(path)
            if not text.strip():
                summary["skipped"] += 1
                continue

            rel = path.relative_to(docs_dir).as_posix()
            result = agent.ingest(
                doc_id=make_doc_id(path, docs_dir),
                text=text,
                metadata={
                    "source": rel,
                    "type": path.suffix.lower().lstrip("."),
                    "model": DEFAULT_BGE_MODEL,
                },
            )
            summary["files"] += 1
            summary["chunks"] += int(result["chunks"])
        except Exception as exc:
            item = {"file": str(path), "error": str(exc)}
            summary["errors"].append(item)
            if not continue_on_error:
                raise

    return summary


def main(argv=None):
    parser = argparse.ArgumentParser(description="Ingest local backend docs into the knowledge-agent RAG index with BGE embeddings.")
    parser.add_argument("--docs-dir", default=DEFAULT_DOCS_DIR, help="Directory containing PDF/HTML/JSON/TXT/MD knowledge files.")
    parser.add_argument("--index-path", default=os.getenv("AGENT_VECTOR_INDEX"), help="Local JSONL vector index path.")
    parser.add_argument("--continue-on-error", action="store_true", help="Skip bad files and report them in the summary.")
    args = parser.parse_args(argv)

    agent = build_ingest_agent(
        index_path=args.index_path,
    )
    summary = ingest_documents(agent=agent, docs_dir=args.docs_dir, continue_on_error=args.continue_on_error)
    print(json.dumps(summary, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
