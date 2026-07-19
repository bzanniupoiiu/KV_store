PYTHON ?= python3

.PHONY: test check run

test:
	PYTHONPATH=. $(PYTHON) -m unittest discover -s tests -v

check:
	$(PYTHON) -m py_compile agent_core.py document_ingest.py embeddings.py grobid_client.py llm.py paper_chunker.py paper_repository.py qdrant_store.py reranker.py server.py

run:
	PYTHONPATH=. $(PYTHON) server.py
