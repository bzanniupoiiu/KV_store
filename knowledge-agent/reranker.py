import math
import os
import re


DEFAULT_RERANKER_MODEL = "BAAI/bge-reranker-v2-m3"
WORD_RE = re.compile(r"[A-Za-z0-9_]+|[\u4e00-\u9fff]", re.UNICODE)


class LexicalReranker:
    """Test double used when model downloads are intentionally disabled."""

    def rerank(self, query, candidates):
        query_tokens = set(WORD_RE.findall(query.lower()))
        for candidate in candidates:
            tokens = set(WORD_RE.findall(candidate.get("text", "").lower()))
            candidate["rerank_score"] = len(query_tokens & tokens) / max(1, len(query_tokens))
        return sorted(candidates, key=lambda item: item["rerank_score"], reverse=True)


class BGEReranker:
    def __init__(self, model_name=DEFAULT_RERANKER_MODEL, use_fp16=None):
        try:
            from FlagEmbedding import FlagReranker
        except ImportError as exc:
            raise RuntimeError("FlagEmbedding is required for BGE reranking") from exc
        if use_fp16 is None:
            use_fp16 = os.getenv("RAG_BGE_USE_FP16", "0") in ("1", "true", "yes")
        self.model = FlagReranker(model_name, use_fp16=use_fp16)

    def rerank(self, query, candidates):
        if not candidates:
            return []
        pairs = [[query, item.get("text", "")] for item in candidates]
        raw_scores = self.model.compute_score(pairs, normalize=False)
        if not isinstance(raw_scores, list):
            raw_scores = [raw_scores]
        for candidate, raw in zip(candidates, raw_scores):
            raw = float(raw)
            candidate["rerank_raw_score"] = raw
            candidate["rerank_score"] = 1.0 / (1.0 + math.exp(-max(-50.0, min(50.0, raw))))
        return sorted(candidates, key=lambda item: item["rerank_score"], reverse=True)


def reranker_from_env(require_real=False):
    backend = os.getenv("RAG_RERANKER_BACKEND", "bge" if require_real else "lexical").lower()
    if backend in ("bge", "flagembedding", "local"):
        return BGEReranker(os.getenv("RAG_RERANKER_MODEL", DEFAULT_RERANKER_MODEL))
    if backend in ("lexical", "test") and not require_real:
        return LexicalReranker()
    raise RuntimeError("production retrieval requires RAG_RERANKER_BACKEND=bge")
