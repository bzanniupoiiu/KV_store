import os
import unittest

from agent_core import ResearchAgent
from embeddings import DEFAULT_BGE_DIM, HashingEmbedder


class FakeStore:
    def __init__(self, candidates):
        self.candidates = candidates
        self.calls = []

    def search(self, vector, limit, paper_ids=None):
        self.calls.append((len(vector), limit, paper_ids))
        return list(self.candidates)


class FakeReranker:
    def rerank(self, question, candidates):
        return sorted(candidates, key=lambda item: item["rerank_score"], reverse=True)


class SpyLLM:
    def __init__(self):
        self.calls = []

    def answer(self, question, sources):
        self.calls.append((question, sources))
        return "A grounded answer [E1]."


def candidate(dense_score=0.91, rerank_score=0.82):
    return {
        "id": "chunk-1",
        "paper_id": "paper-1",
        "title": "Mamba for Hyperspectral Image Classification",
        "section": "Experiments",
        "content_type": "experiment",
        "page_start": 5,
        "page_end": 6,
        "text": "The model improves classification accuracy.",
        "dense_score": dense_score,
        "rerank_score": rerank_score,
    }


class AgentCoreTest(unittest.TestCase):
    def setUp(self):
        self.old_dense = os.environ.get("RAG_MIN_DENSE_SCORE")
        self.old_rerank = os.environ.get("RAG_MIN_RERANK_SCORE")
        os.environ["RAG_MIN_DENSE_SCORE"] = "0.25"
        os.environ["RAG_MIN_RERANK_SCORE"] = "0.55"

    def tearDown(self):
        for key, value in (
            ("RAG_MIN_DENSE_SCORE", self.old_dense),
            ("RAG_MIN_RERANK_SCORE", self.old_rerank),
        ):
            if value is None:
                os.environ.pop(key, None)
            else:
                os.environ[key] = value

    def test_hashing_embedder_is_a_normalized_1024_dimensional_test_double(self):
        vector = HashingEmbedder().embed_query("hyperspectral mamba")
        self.assertEqual(len(vector), DEFAULT_BGE_DIM)
        self.assertAlmostEqual(sum(value * value for value in vector), 1.0, places=5)

    def test_retrieve_caps_dense_search_at_twenty_and_builds_citations(self):
        store = FakeStore([candidate()])
        agent = ResearchAgent(store, HashingEmbedder(), FakeReranker())

        result = agent.retrieve("What is the reported accuracy?", top_k=100)

        self.assertEqual(store.calls[0][1], 20)
        self.assertTrue(result["answerable"])
        self.assertEqual(result["sources"][0]["citation_id"], "E1")
        self.assertIn("[E1]", result["prompt"])

    def test_low_confidence_evidence_refuses_to_answer_and_never_calls_llm(self):
        llm = SpyLLM()
        agent = ResearchAgent(
            FakeStore([candidate(rerank_score=0.40)]),
            HashingEmbedder(),
            FakeReranker(),
            llm,
        )

        result = agent.ask("Does the paper prove this claim?")

        self.assertFalse(result["answerable"])
        self.assertEqual(result["reason"], "NO_RELEVANT_EVIDENCE")
        self.assertEqual(llm.calls, [])

    def test_answer_uses_only_ranked_sources(self):
        llm = SpyLLM()
        agent = ResearchAgent(
            FakeStore([candidate()]), HashingEmbedder(), FakeReranker(), llm
        )

        result = agent.ask("Summarize the experiment.")

        self.assertEqual(result["answer"], "A grounded answer [E1].")
        self.assertEqual(len(llm.calls), 1)
        self.assertEqual(llm.calls[0][1][0]["citation_id"], "E1")


if __name__ == "__main__":
    unittest.main()
