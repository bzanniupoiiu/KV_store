PYTHON ?= python3

.PHONY: test check run

test:
	PYTHONPATH=. $(PYTHON) -m unittest discover -s tests -v

check:
	$(PYTHON) -m py_compile agent_core.py document_ingest.py embeddings.py ingest_docs.py kvstore_client.py local_vector_store.py llm.py server.py

run:
	PYTHONPATH=. $(PYTHON) server.py
