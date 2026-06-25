import json
import math
import os
from pathlib import Path


DEFAULT_INDEX_PATH = "/home/raoyipeng/ai-chat/knowledge-agent/cache/rag_vectors.jsonl"


def _norm(vector):
    return math.sqrt(sum(float(x) * float(x) for x in vector))


def _cosine(a, b, norm_a=None, norm_b=None):
    if norm_a is None:
        norm_a = _norm(a)
    if norm_b is None:
        norm_b = _norm(b)
    if norm_a <= 0.0 or norm_b <= 0.0:
        return -1.0
    return sum(float(x) * float(y) for x, y in zip(a, b)) / (norm_a * norm_b)


class LocalVectorStore:
    """Small persistent vector store for the RAG knowledge base.

    AICacheDB is kept for semantic answer caching. The RAG document chunks live
    in this independent local index, so importing backend PDFs does not pollute
    the online question/answer cache or the RDMA master/slave replication path.
    """

    def __init__(self, path=None, dim=None):
        self.path = Path(path or os.getenv("AGENT_VECTOR_INDEX", DEFAULT_INDEX_PATH))
        self.dim = int(dim) if dim is not None else None
        self.items = {}
        self.path.parent.mkdir(parents=True, exist_ok=True)
        self._load()

    def upsert(self, key, answer, vector):
        vector = [float(x) for x in vector]
        if self.dim is None:
            self.dim = len(vector)
        if len(vector) != self.dim:
            raise ValueError(f"vector dim mismatch: got={len(vector)} expected={self.dim}")

        self.items[key] = {
            "key": key,
            "answer": answer,
            "vector": vector,
            "norm": _norm(vector),
        }
        self._flush()

    def search(self, vector, top_k=5, threshold=0.2):
        vector = [float(x) for x in vector]
        if self.dim is not None and len(vector) != self.dim:
            raise ValueError(f"vector dim mismatch: got={len(vector)} expected={self.dim}")

        query_norm = _norm(vector)
        hits = []
        for item in self.items.values():
            score = _cosine(vector, item["vector"], query_norm, item.get("norm"))
            if score >= threshold:
                hits.append({
                    "key": item["key"],
                    "answer": item["answer"],
                    "score": score,
                })

        hits.sort(key=lambda x: x["score"], reverse=True)
        return hits[:int(top_k)]

    def _load(self):
        if not self.path.exists():
            return

        with self.path.open("r", encoding="utf-8") as fp:
            for line in fp:
                line = line.strip()
                if not line:
                    continue
                item = json.loads(line)
                vector = [float(x) for x in item["vector"]]
                if self.dim is None:
                    self.dim = len(vector)
                if len(vector) != self.dim:
                    continue
                item["vector"] = vector
                item["norm"] = float(item.get("norm") or _norm(vector))
                self.items[item["key"]] = item

    def _flush(self):
        tmp_path = self.path.with_suffix(self.path.suffix + ".tmp")
        with tmp_path.open("w", encoding="utf-8") as fp:
            for item in self.items.values():
                fp.write(json.dumps(item, ensure_ascii=False, separators=(",", ":")))
                fp.write("\n")
        tmp_path.replace(self.path)
