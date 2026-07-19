import tempfile
import unittest

try:
    from qdrant_client import QdrantClient
    from paper_chunker import PaperChunk
    from qdrant_store import QdrantVectorStore
except ImportError:
    QdrantClient = None


@unittest.skipUnless(QdrantClient is not None, "qdrant-client is not installed")
class QdrantStoreTest(unittest.TestCase):
    def test_replace_and_filtered_search_preserve_chunk_metadata(self):
        with tempfile.TemporaryDirectory() as directory:
            store = QdrantVectorStore(
                client=QdrantClient(path=directory),
                collection="test_papers",
                dim=4,
            )
            chunks = [
                PaperChunk(
                    id="efb6f4ec-c6fc-4e20-943b-c228981fe44b",
                    paper_id="paper-1",
                    parent_id="paper-1:section:0",
                    ordinal=0,
                    title="Paper One",
                    section="Methods",
                    content_type="method",
                    page_start=2,
                    page_end=2,
                    text="spectral spatial state space model",
                    token_count=6,
                )
            ]

            store.replace_paper("paper-1", chunks, [[1.0, 0.0, 0.0, 0.0]])
            result = store.search(
                [1.0, 0.0, 0.0, 0.0], limit=20, paper_ids=["paper-1"]
            )

            self.assertEqual(len(result), 1)
            self.assertEqual(result[0]["paper_id"], "paper-1")
            self.assertEqual(result[0]["section"], "Methods")
            self.assertGreater(result[0]["dense_score"], 0.99)

            self.assertEqual(
                store.search(
                    [1.0, 0.0, 0.0, 0.0], limit=20, paper_ids=["paper-2"]
                ),
                [],
            )


if __name__ == "__main__":
    unittest.main()
