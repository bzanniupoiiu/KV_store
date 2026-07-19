import os
from pathlib import Path

from qdrant_client import QdrantClient, models


DEFAULT_COLLECTION = "sci_paper_chunks_bge_m3_v1"
DEFAULT_LOCAL_PATH = Path(__file__).resolve().parent / "cache" / "qdrant"


class QdrantVectorStore:
    def __init__(self, client=None, collection=None, dim=1024):
        self.collection = collection or os.getenv("QDRANT_COLLECTION", DEFAULT_COLLECTION)
        self.dim = int(dim)
        if client is not None:
            self.client = client
        elif os.getenv("QDRANT_URL"):
            self.client = QdrantClient(url=os.environ["QDRANT_URL"])
        else:
            path = Path(os.getenv("QDRANT_LOCAL_PATH", DEFAULT_LOCAL_PATH))
            path.mkdir(parents=True, exist_ok=True)
            self.client = QdrantClient(path=str(path))
        self._ensure_collection()

    def _ensure_collection(self):
        if self.client.collection_exists(self.collection):
            info = self.client.get_collection(self.collection)
            size = info.config.params.vectors.size
            if int(size) != self.dim:
                raise RuntimeError(
                    f"Qdrant dimension mismatch: got={size} expected={self.dim}; use a new collection"
                )
            return
        self.client.create_collection(
            collection_name=self.collection,
            vectors_config=models.VectorParams(size=self.dim, distance=models.Distance.COSINE),
            hnsw_config=models.HnswConfigDiff(m=16, ef_construct=128),
        )

    def replace_paper(self, paper_id, chunks, vectors):
        if len(chunks) != len(vectors):
            raise ValueError("chunks and vectors length mismatch")
        self.client.delete(
            collection_name=self.collection,
            points_selector=models.FilterSelector(
                filter=models.Filter(
                    must=[models.FieldCondition(key="paper_id", match=models.MatchValue(value=paper_id))]
                )
            ),
            wait=True,
        )
        points = []
        for chunk, vector in zip(chunks, vectors):
            if len(vector) != self.dim:
                raise ValueError(f"vector dimension must be {self.dim}")
            points.append(models.PointStruct(id=chunk.id, vector=vector, payload=chunk.payload()))
        if points:
            self.client.upsert(self.collection, points=points, wait=True)

    def search(self, query_vector, limit=20, paper_ids=None):
        if len(query_vector) != self.dim:
            raise ValueError(f"query vector dimension must be {self.dim}")
        query_filter = None
        if paper_ids:
            query_filter = models.Filter(
                must=[models.FieldCondition(key="paper_id", match=models.MatchAny(any=list(paper_ids)))]
            )
        response = self.client.query_points(
            collection_name=self.collection,
            query=query_vector,
            query_filter=query_filter,
            limit=int(limit),
            with_payload=True,
            search_params=models.SearchParams(hnsw_ef=max(64, int(limit) * 4), exact=False),
        )
        return [dict(point.payload or {}, dense_score=float(point.score)) for point in response.points]
