import hashlib
import math
import os
import re


TOKEN_RE = re.compile(r"[\w\u4e00-\u9fff]+", re.UNICODE)
DEFAULT_BGE_MODEL = "BAAI/bge-m3"
DEFAULT_BGE_DIM = 1024


def _normalize(vector):
    values = [float(value) for value in vector]
    norm = math.sqrt(sum(value * value for value in values))
    if norm <= 0.0:
        return values
    return [value / norm for value in values]


def _as_rows(value):
    if hasattr(value, "tolist"):
        value = value.tolist()
    return value


def _env_bool(name, default=False):
    raw = os.getenv(name)
    if raw is None:
        return default
    return raw.strip().lower() in ("1", "true", "yes", "on")


class HashingEmbedder:
    """Deterministic test double. Production PDF ingestion must use BGE-M3."""

    def __init__(self, dim=DEFAULT_BGE_DIM):
        self.dim = int(dim)

    def _embed(self, text):
        vector = [0.0] * self.dim
        for token in TOKEN_RE.findall((text or "").lower()):
            digest = hashlib.sha256(token.encode("utf-8")).digest()
            bucket = int.from_bytes(digest[:4], "big") % self.dim
            vector[bucket] += 1.0 if digest[4] & 1 else -1.0
        return _normalize(vector)

    def embed_document(self, text):
        return self._embed(text)

    def embed_documents(self, texts):
        return [self._embed(text) for text in texts]

    def embed_query(self, text):
        return self._embed(text)


class BGEM3Embedder:
    """Local dense embeddings backed by BAAI/bge-m3 (1024 dimensions)."""

    def __init__(self, model_name=DEFAULT_BGE_MODEL, use_fp16=None):
        if use_fp16 is None:
            use_fp16 = _env_bool("RAG_BGE_USE_FP16", default=False)
        try:
            from FlagEmbedding import BGEM3FlagModel
        except ImportError as exc:
            raise RuntimeError(
                "FlagEmbedding is required. Install requirements-bge.txt first."
            ) from exc

        self.model_name = model_name
        self.model = BGEM3FlagModel(model_name, use_fp16=use_fp16)
        self.batch_size = max(1, int(os.getenv("RAG_EMBED_BATCH_SIZE", "16")))
        self.max_length = max(128, int(os.getenv("RAG_EMBED_MAX_LENGTH", "2048")))

    def _encode(self, texts):
        output = self.model.encode(
            [text or "" for text in texts],
            batch_size=self.batch_size,
            max_length=self.max_length,
            return_dense=True,
            return_sparse=False,
            return_colbert_vecs=False,
        )
        rows = _as_rows(output["dense_vecs"])
        vectors = [_normalize(row) for row in rows]
        for vector in vectors:
            if len(vector) != DEFAULT_BGE_DIM:
                raise RuntimeError(
                    f"BGE-M3 dimension mismatch: got={len(vector)} expected={DEFAULT_BGE_DIM}"
                )
        return vectors

    def embed_document(self, text):
        return self._encode([text])[0]

    def embed_documents(self, texts):
        return self._encode(texts)

    def embed_query(self, text):
        # BGE-M3 does not require the v1.5 query instruction prefix.
        return self._encode([text])[0]


def embedder_from_env(require_real=False):
    backend = os.getenv(
        "RAG_EMBEDDING_BACKEND", "bge-m3" if require_real else "hashing"
    ).strip().lower()
    if backend in ("bge", "bge-m3", "flagembedding", "local"):
        return BGEM3Embedder(os.getenv("RAG_EMBEDDING_MODEL", DEFAULT_BGE_MODEL))
    if backend in ("hashing", "test", "offline") and not require_real:
        return HashingEmbedder(int(os.getenv("RAG_EMBEDDING_DIM", DEFAULT_BGE_DIM)))
    raise RuntimeError("PDF ingestion requires RAG_EMBEDDING_BACKEND=bge-m3")
