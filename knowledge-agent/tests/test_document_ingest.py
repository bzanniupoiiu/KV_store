import tempfile
import unittest
from pathlib import Path

from agent_core import KnowledgeAgent, LineBreakChunker
from document_ingest import DEFAULT_DOCS_DIR, extract_text_from_path, ingest_documents
from embeddings import DEFAULT_BGE_DIM, DEFAULT_BGE_MODEL


class CapturingStore:
    def __init__(self):
        self.upserts = []

    def upsert(self, key, answer, vector):
        self.upserts.append((key, answer, vector))

    def search(self, vector, top_k, threshold):
        return []


class FixedBgeEmbedder:
    model_name = DEFAULT_BGE_MODEL

    def __init__(self):
        self.documents = []

    def embed(self, text):
        return self.embed_document(text)

    def embed_document(self, text):
        self.documents.append(text)
        return [1.0] + [0.0] * (DEFAULT_BGE_DIM - 1)

    def embed_query(self, text):
        return [0.0, 1.0] + [0.0] * (DEFAULT_BGE_DIM - 2)


class NullLLM:
    def answer(self, question, contexts):
        return ""


class DocumentIngestTest(unittest.TestCase):
    def test_default_docs_dir_matches_project_docs_folder(self):
        self.assertEqual(DEFAULT_DOCS_DIR, "/home/raoyipeng/ai-chat/knowledge-agent/docs")

    def test_line_break_chunker_splits_on_newlines_and_ignores_empty_lines(self):
        chunker = LineBreakChunker(min_chars=1, max_chars=200)

        chunks = chunker.chunk("first paragraph\n\nsecond paragraph\nthird paragraph\n")

        self.assertEqual(chunks, ["first paragraph", "second paragraph", "third paragraph"])

    def test_extract_text_supports_plain_html_and_json_files(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            html_path = root / "nginx.html"
            json_path = root / "redis.json"
            txt_path = root / "note.txt"
            html_path.write_text("<html><body><h1>Nginx</h1><script>bad()</script><p>proxy cache</p></body></html>", encoding="utf-8")
            json_path.write_text('{"command":"GET","summary":"Get the value of a key"}', encoding="utf-8")
            txt_path.write_text("line one\nline two", encoding="utf-8")

            self.assertIn("Nginx", extract_text_from_path(html_path))
            self.assertNotIn("bad()", extract_text_from_path(html_path))
            self.assertIn('"summary": "Get the value of a key"', extract_text_from_path(json_path))
            self.assertEqual(extract_text_from_path(txt_path), "line one\nline two")

    def test_ingest_documents_writes_512_dimensional_bge_vectors_with_source_metadata(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            (root / "backend.txt").write_text(
                "PostgreSQL stores relational data.\n\nRedis is an in-memory cache.\n",
                encoding="utf-8",
            )
            (root / "ignore.bin").write_bytes(b"not indexed")

            store = CapturingStore()
            embedder = FixedBgeEmbedder()
            agent = KnowledgeAgent(
                store=store,
                embedder=embedder,
                llm=NullLLM(),
                chunker=LineBreakChunker(min_chars=1, max_chars=200),
            )

            summary = ingest_documents(agent=agent, docs_dir=root)

            self.assertEqual(summary["files"], 1)
            self.assertEqual(summary["chunks"], 2)
            self.assertEqual(len(store.upserts), 2)
            self.assertEqual(len(store.upserts[0][2]), DEFAULT_BGE_DIM)
            self.assertIn("source=backend.txt", store.upserts[0][1])
            self.assertIn("model=BAAI/bge-small-zh-v1.5", store.upserts[0][1])
            self.assertEqual(embedder.documents, ["PostgreSQL stores relational data.", "Redis is an in-memory cache."])


if __name__ == "__main__":
    unittest.main()
