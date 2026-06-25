import hashlib
import re


class KnowledgeChunker:
    def __init__(self, chunk_size=800, overlap=120):
        self.chunk_size = int(chunk_size)
        self.overlap = int(overlap)
        if self.chunk_size <= 0:
            raise ValueError("chunk_size must be positive")
        if self.overlap < 0 or self.overlap >= self.chunk_size:
            raise ValueError("overlap must be >= 0 and smaller than chunk_size")

    def chunk(self, text):
        text = (text or "").strip()
        if not text:
            return []

        chunks = []
        start = 0
        while start < len(text):
            end = min(len(text), start + self.chunk_size)
            chunk = text[start:end].strip()
            if chunk:
                chunks.append(chunk)
            if end >= len(text):
                break
            start = end - self.overlap

        return chunks


class LineBreakChunker:
    """Chunk text by line breaks first, then merge or split only when necessary.

    PDF extraction often keeps visual line breaks. For this knowledge base we
    treat every non-empty line as the primary semantic boundary because the user
    wants chunks split by carriage returns. Very short lines can still be merged
    into a compact chunk, and very long lines are split as a size guard.
    """

    def __init__(self, min_chars=300, max_chars=1200):
        self.min_chars = int(min_chars)
        self.max_chars = int(max_chars)
        if self.min_chars <= 0:
            raise ValueError("min_chars must be positive")
        if self.max_chars <= 0:
            raise ValueError("max_chars must be positive")
        if self.min_chars > self.max_chars:
            raise ValueError("min_chars must be <= max_chars")

    def chunk(self, text):
        lines = self._lines(text)
        if not lines:
            return []

        chunks = []
        pending = []

        for line in lines:
            if len(line) > self.max_chars:
                self._flush(pending, chunks)
                chunks.extend(self._split_long_line(line))
                continue

            if not pending:
                pending.append(line)
                continue

            candidate_len = len("\n".join(pending)) + 1 + len(line)
            pending_len = len("\n".join(pending))

            if pending_len < self.min_chars and candidate_len <= self.max_chars:
                pending.append(line)
            else:
                self._flush(pending, chunks)
                pending.append(line)

        self._flush(pending, chunks)
        return chunks

    def _lines(self, text):
        # Normalize whitespace inside each line but keep the original newline
        # boundaries as chunk boundaries.
        return [
            re.sub(r"\s+", " ", line.strip())
            for line in (text or "").splitlines()
            if line.strip()
        ]

    def _split_long_line(self, line):
        return [
            line[start:start + self.max_chars].strip()
            for start in range(0, len(line), self.max_chars)
            if line[start:start + self.max_chars].strip()
        ]

    def _flush(self, pending, chunks):
        if pending:
            chunks.append("\n".join(pending))
            pending.clear()


class KnowledgeAgent:
    def __init__(self, store, embedder, llm, chunker=None):
        self.store = store
        self.embedder = embedder
        self.llm = llm
        self.chunker = chunker or KnowledgeChunker()

    def ingest(self, doc_id, text, metadata=None):
        metadata = metadata or {}
        chunks = self.chunker.chunk(text)
        stored = 0

        for idx, chunk in enumerate(chunks):
            key = self._chunk_key(doc_id, idx, chunk)
            answer = self._format_answer(doc_id, idx, chunk, metadata)
            vector = self._embed_document(chunk)
            self.store.upsert(key, answer, vector)
            stored += 1

        return {"doc_id": doc_id, "chunks": stored}

    def ask(self, question, top_k=5, threshold=0.2):
        vector = self._embed_query(question)
        contexts = self.store.search(vector, top_k=top_k, threshold=threshold)
        answer = self.llm.answer(question, contexts)
        return {
            "question": question,
            "answer": answer,
            "sources": contexts,
        }

    def _embed_document(self, text):
        embed = getattr(self.embedder, "embed_document", self.embedder.embed)
        return embed(text)

    def _embed_query(self, text):
        embed = getattr(self.embedder, "embed_query", self.embedder.embed)
        return embed(text)

    def _chunk_key(self, doc_id, idx, chunk):
        digest = hashlib.sha1(chunk.encode("utf-8")).hexdigest()[:12]
        return f"{doc_id}:{idx}:{digest}"

    def _format_answer(self, doc_id, idx, chunk, metadata):
        meta = " ".join(f"{k}={v}" for k, v in sorted(metadata.items()))
        prefix = f"doc={doc_id} chunk={idx}"
        if meta:
            prefix += f" {meta}"
        return f"{prefix}\n{chunk}"
