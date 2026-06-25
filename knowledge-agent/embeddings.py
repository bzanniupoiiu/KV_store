import hashlib
import json
import math
import os
import re
import urllib.request


TOKEN_RE = re.compile(r"[\w\u4e00-\u9fff]+", re.UNICODE)
DEFAULT_BGE_MODEL = "BAAI/bge-small-zh-v1.5"
DEFAULT_BGE_DIM = 512
DEFAULT_BGE_QUERY_INSTRUCTION = "为这个句子生成表示以用于检索相关文章："


def vector_to_csv(vector):
    return ",".join(f"{x:.8f}" for x in vector)


def _normalize(vector):
    norm = math.sqrt(sum(x * x for x in vector))
    if norm == 0.0:
        return vector
    return [x / norm for x in vector]


def _as_vector(value):
    if hasattr(value, "tolist"):
        value = value.tolist()

    while isinstance(value, (list, tuple)) and value and isinstance(value[0], (list, tuple)):
        value = value[0]

    return [float(x) for x in value]


def _env_bool(name, default=False):
    raw = os.getenv(name)
    if raw is None:
        return default
    return raw.strip().lower() in ("1", "true", "yes", "on")


class HashingEmbedder:
    """Deterministic local embedder for offline development and smoke tests."""

    def __init__(self, dim=DEFAULT_BGE_DIM):
        self.dim = int(dim)
        if self.dim <= 0:
            raise ValueError("dim must be positive")

    def embed(self, text):
        vec = [0.0] * self.dim
        tokens = TOKEN_RE.findall((text or "").lower())

        for token in tokens:
            digest = hashlib.sha256(token.encode("utf-8")).digest()
            bucket = int.from_bytes(digest[:4], "big") % self.dim
            sign = 1.0 if digest[4] & 1 else -1.0
            vec[bucket] += sign

        return _normalize(vec)

    def embed_document(self, text):
        return self.embed(text)

    def embed_query(self, text):
        return self.embed(text)


class OpenAICompatibleEmbedder:
    """Embedding client for OpenAI-compatible /v1/embeddings services."""

    def __init__(self, url, model, api_key=None, timeout=30):
        self.url = url.rstrip("/")
        self.model = model
        self.api_key = api_key
        self.timeout = timeout

    def embed(self, text):
        payload = json.dumps({"model": self.model, "input": text}).encode("utf-8")
        req = urllib.request.Request(
            self.url,
            data=payload,
            headers={
                "Content-Type": "application/json",
                **({"Authorization": f"Bearer {self.api_key}"} if self.api_key else {}),
            },
            method="POST",
        )

        with urllib.request.urlopen(req, timeout=self.timeout) as resp:
            data = json.loads(resp.read().decode("utf-8"))

        return [float(x) for x in data["data"][0]["embedding"]]

    def embed_document(self, text):
        return self.embed(text)

    def embed_query(self, text):
        return self.embed(text)


class FlagEmbeddingEmbedder:
    """Local BGE embedder backed by FlagEmbedding.

    BGE v1.5 works best for retrieval when the query side uses a retrieval
    instruction while stored passages stay as the original text. The Agent calls
    embed_document() while ingesting and embed_query() while asking.
    """

    def __init__(
        self,
        model_name=DEFAULT_BGE_MODEL,
        query_instruction=DEFAULT_BGE_QUERY_INSTRUCTION,
        use_fp16=None,
    ):
        self.model_name = model_name
        self.query_instruction = query_instruction
        if use_fp16 is None:
            use_fp16 = _env_bool("AGENT_BGE_USE_FP16", default=False)

        try:
            from FlagEmbedding import FlagModel
        except ImportError as exc:
            raise RuntimeError(
                "FlagEmbedding is required for local BGE embeddings. "
                "Install knowledge-agent/requirements-bge.txt or expose BGE "
                "through AGENT_EMBEDDING_URL."
            ) from exc

        self.model = FlagModel(
            model_name,
            query_instruction_for_retrieval=query_instruction,
            use_fp16=use_fp16,
        )

    def embed(self, text):
        return self.embed_document(text)

    def embed_document(self, text):
        encode = getattr(self.model, "encode_corpus", None) or getattr(self.model, "encode")
        return self._encode_one(encode, text or "")

    def embed_query(self, text):
        encode_queries = getattr(self.model, "encode_queries", None)
        if encode_queries is not None:
            return self._encode_one(encode_queries, text or "")

        # Older FlagEmbedding versions do not expose encode_queries(); applying
        # the Chinese retrieval instruction manually keeps query/document roles
        # aligned with the BGE model card recommendation.
        return self._encode_one(getattr(self.model, "encode"), self.query_instruction + (text or ""))

    def _encode_one(self, encode, text):
        return _normalize(_as_vector(encode([text])))


def embedder_from_env(require_real=False):
    url = os.getenv("AGENT_EMBEDDING_URL")
    model = os.getenv("AGENT_EMBEDDING_MODEL", DEFAULT_BGE_MODEL)
    default_backend = "flagembedding" if require_real else "hashing"
    backend = os.getenv("AGENT_EMBEDDING_BACKEND", default_backend).strip().lower()
    api_key = os.getenv("OPENAI_API_KEY")

    if url:
        return OpenAICompatibleEmbedder(url=url, model=model, api_key=api_key)

    if backend in ("bge", "flagembedding", "local-bge"):
        return FlagEmbeddingEmbedder(
            model_name=model,
            query_instruction=os.getenv("AGENT_BGE_QUERY_INSTRUCTION", DEFAULT_BGE_QUERY_INSTRUCTION),
        )

    if backend in ("", "hashing", "offline", "dev"):
        if require_real:
            raise RuntimeError(
                "Real embeddings are required for kvstore ingestion. "
                "Set AGENT_EMBEDDING_BACKEND=flagembedding or AGENT_EMBEDDING_URL."
            )
        return HashingEmbedder(dim=int(os.getenv("AGENT_EMBEDDING_DIM", str(DEFAULT_BGE_DIM))))

    raise ValueError(
        "AGENT_EMBEDDING_BACKEND must be one of: bge, flagembedding, "
        "local-bge, hashing, offline, dev"
    )
