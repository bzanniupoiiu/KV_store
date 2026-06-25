import os
import sys
import tempfile
import types
import unittest

from agent_core import KnowledgeAgent, KnowledgeChunker
from embeddings import (
    DEFAULT_BGE_DIM,
    DEFAULT_BGE_MODEL,
    DEFAULT_BGE_QUERY_INSTRUCTION,
    FlagEmbeddingEmbedder,
    HashingEmbedder,
    OpenAICompatibleEmbedder,
    embedder_from_env,
)
from local_vector_store import LocalVectorStore


class FakeStore:
    def __init__(self):
        self.upserts = []
        self.searches = []

    def upsert(self, key, answer, vector):
        self.upserts.append((key, answer, vector))

    def search(self, vector, top_k, threshold):
        self.searches.append((vector, top_k, threshold))
        return [
            {
                "key": "doc:0",
                "answer": "RDMA write sends the snapshot directly to slave memory.",
                "score": 0.98,
            }
        ]


class FakeLLM:
    def answer(self, question, contexts):
        return "answer: " + contexts[0]["answer"]


class RoleAwareEmbedder:
    def __init__(self):
        self.calls = []

    def embed(self, text):
        self.calls.append(("generic", text))
        return [0.0, 0.0]

    def embed_document(self, text):
        self.calls.append(("document", text))
        return [1.0, 0.0]

    def embed_query(self, text):
        self.calls.append(("query", text))
        return [0.0, 1.0]


class AgentCoreTest(unittest.TestCase):
    def setUp(self):
        self._env_keys = [
            "AGENT_EMBEDDING_URL",
            "AGENT_EMBEDDING_MODEL",
            "AGENT_EMBEDDING_DIM",
            "AGENT_EMBEDDING_BACKEND",
        ]
        self._old_env = {key: os.environ.get(key) for key in self._env_keys}

    def tearDown(self):
        for key, value in self._old_env.items():
            if value is None:
                os.environ.pop(key, None)
            else:
                os.environ[key] = value

    def test_hashing_embedder_is_normalized_and_stable(self):
        embedder = HashingEmbedder(dim=16)

        first = embedder.embed("rdma write replication")
        second = embedder.embed("rdma write replication")

        self.assertEqual(first, second)
        self.assertEqual(len(first), 16)
        self.assertAlmostEqual(sum(x * x for x in first) ** 0.5, 1.0, places=5)

    def test_hashing_embedder_default_dimension_matches_bge_small_zh(self):
        self.assertEqual(HashingEmbedder().dim, DEFAULT_BGE_DIM)

    def test_openai_compatible_embedder_defaults_to_bge_small_zh(self):
        os.environ["AGENT_EMBEDDING_URL"] = "http://127.0.0.1:9/v1/embeddings"
        os.environ.pop("AGENT_EMBEDDING_MODEL", None)

        embedder = embedder_from_env()

        self.assertIsInstance(embedder, OpenAICompatibleEmbedder)
        self.assertEqual(embedder.model, DEFAULT_BGE_MODEL)

    def test_flag_embedding_embedder_adds_instruction_only_to_query(self):
        encoded_inputs = []

        class FakeFlagModel:
            def __init__(self, model_name, query_instruction_for_retrieval, use_fp16):
                self.model_name = model_name
                self.query_instruction_for_retrieval = query_instruction_for_retrieval
                self.use_fp16 = use_fp16

            def encode(self, texts):
                encoded_inputs.extend(("doc", text) for text in texts)
                return [[1.0, 0.0] for _ in texts]

            def encode_queries(self, texts):
                encoded_inputs.extend(("query", text) for text in texts)
                return [[0.0, 1.0] for _ in texts]

        previous = sys.modules.get("FlagEmbedding")
        sys.modules["FlagEmbedding"] = types.SimpleNamespace(FlagModel=FakeFlagModel)
        try:
            embedder = FlagEmbeddingEmbedder(model_name=DEFAULT_BGE_MODEL, use_fp16=False)
            self.assertEqual(embedder.embed_document("企业知识库"), [1.0, 0.0])
            self.assertEqual(embedder.embed_query("怎么同步"), [0.0, 1.0])
        finally:
            if previous is None:
                sys.modules.pop("FlagEmbedding", None)
            else:
                sys.modules["FlagEmbedding"] = previous

        self.assertIn(("doc", "企业知识库"), encoded_inputs)
        self.assertIn(("query", "怎么同步"), encoded_inputs)
        self.assertNotIn(("doc", DEFAULT_BGE_QUERY_INSTRUCTION + "企业知识库"), encoded_inputs)

    def test_agent_uses_document_and_query_embedding_paths(self):
        store = FakeStore()
        embedder = RoleAwareEmbedder()
        agent = KnowledgeAgent(
            store=store,
            embedder=embedder,
            llm=FakeLLM(),
            chunker=KnowledgeChunker(chunk_size=128, overlap=0),
        )

        agent.ingest("rdma", "RDMA write full sync.")
        agent.ask("How does RDMA sync work?")

        self.assertIn(("document", "RDMA write full sync."), embedder.calls)
        self.assertIn(("query", "How does RDMA sync work?"), embedder.calls)
        self.assertNotIn(("generic", "RDMA write full sync."), embedder.calls)

    def test_agent_ingests_chunks_and_answers_with_retrieved_context(self):
        store = FakeStore()
        agent = KnowledgeAgent(
            store=store,
            embedder=HashingEmbedder(dim=16),
            llm=FakeLLM(),
            chunker=KnowledgeChunker(chunk_size=32, overlap=8),
        )

        ingest = agent.ingest("rdma", "RDMA write full sync. eBPF incremental sync.")
        answer = agent.ask("How does full sync work?", top_k=3, threshold=0.2)

        self.assertGreaterEqual(ingest["chunks"], 2)
        self.assertEqual(len(store.upserts), ingest["chunks"])
        self.assertEqual(store.searches[0][1], 3)
        self.assertIn("RDMA write sends", answer["answer"])
        self.assertEqual(answer["sources"][0]["key"], "doc:0")

    def test_local_vector_store_persists_rag_chunks_outside_aicachedb(self):
        with tempfile.TemporaryDirectory() as tmp:
            index_path = os.path.join(tmp, "rag_vectors.jsonl")
            store = LocalVectorStore(path=index_path, dim=2)

            store.upsert("doc:0", "RDMA write full sync", [1.0, 0.0])

            reopened = LocalVectorStore(path=index_path, dim=2)
            hits = reopened.search([1.0, 0.0], top_k=1, threshold=0.9)

            self.assertEqual(hits[0]["key"], "doc:0")
            self.assertEqual(hits[0]["answer"], "RDMA write full sync")


if __name__ == "__main__":
    unittest.main()
