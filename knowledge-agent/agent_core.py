import os


DEFAULT_RETRIEVAL_TOP_K = 20
DEFAULT_EVIDENCE_TOP_K = 6


class ResearchAgent:
    def __init__(self, store, embedder, reranker, llm=None):
        self.store = store
        self.embedder = embedder
        self.reranker = reranker
        self.llm = llm
        self.min_rerank_score = float(os.getenv("RAG_MIN_RERANK_SCORE", "0.55"))
        self.min_dense_score = float(os.getenv("RAG_MIN_DENSE_SCORE", "0.25"))

    def retrieve(self, question, paper_ids=None, top_k=DEFAULT_RETRIEVAL_TOP_K,
                 evidence_top_k=DEFAULT_EVIDENCE_TOP_K):
        question = (question or "").strip()
        if not question:
            raise ValueError("question is required")

        top_k = min(DEFAULT_RETRIEVAL_TOP_K, max(1, int(top_k)))
        query_vector = self.embedder.embed_query(question)
        candidates = self.store.search(query_vector, limit=top_k, paper_ids=paper_ids)
        candidates = [
            item for item in candidates
            if float(item.get("dense_score", -1.0)) >= self.min_dense_score
        ]
        ranked = self.reranker.rerank(question, candidates)
        evidence = ranked[:max(1, min(int(evidence_top_k), 8))]
        answerable = bool(
            evidence and float(evidence[0].get("rerank_score", 0.0)) >= self.min_rerank_score
        )

        sources = []
        if answerable:
            for index, item in enumerate(evidence, 1):
                sources.append({
                    "citation_id": f"E{index}",
                    "chunk_id": item.get("id"),
                    "paper_id": item.get("paper_id"),
                    "paper_title": item.get("title"),
                    "section": item.get("section"),
                    "content_type": item.get("content_type"),
                    "page_start": item.get("page_start"),
                    "page_end": item.get("page_end"),
                    "text": item.get("text"),
                    "dense_score": item.get("dense_score"),
                    "rerank_score": item.get("rerank_score"),
                })

        return {
            "question": question,
            "answerable": answerable,
            "reason": None if answerable else "NO_RELEVANT_EVIDENCE",
            "retrieved_count": len(candidates),
            "sources": sources,
            "prompt": self.build_grounded_prompt(question, sources) if answerable else None,
        }

    def ask(self, question, paper_ids=None):
        result = self.retrieve(question, paper_ids=paper_ids)
        if not result["answerable"]:
            result["answer"] = "未在已导入的 PDF 论文中找到足够相关的证据，因此暂不回答。"
            return result
        if self.llm is None:
            result["answer"] = None
            return result
        result["answer"] = self.llm.answer(question, result["sources"])
        return result

    @staticmethod
    def build_grounded_prompt(question, sources):
        evidence = []
        for source in sources:
            pages = source.get("page_start")
            if source.get("page_end") and source.get("page_end") != pages:
                pages = f"{pages}-{source['page_end']}"
            evidence.append(
                f"[{source['citation_id']}]\n"
                f"论文：{source.get('paper_title', '')}\n"
                f"章节：{source.get('section', '')}\n"
                f"页码：{pages or '无法可靠映射'}\n"
                f"原文：{source.get('text', '')}"
            )
        return (
            "你是一名严谨的科研助手。只能依据下列论文证据回答问题。\n"
            "要求：\n"
            "1. 不得使用证据之外的事实，不得编造论文、页码、公式或实验结果。\n"
            "2. 每个事实性结论后标注引用编号，例如 [E1]。\n"
            "3. 区分论文明确结论与基于证据的推断，推断必须明确标注。\n"
            "4. 使用中文回答，保留必要的英文术语、模型名和公式符号。\n\n"
            f"问题：{question}\n\n论文证据：\n" + "\n\n".join(evidence)
        )
