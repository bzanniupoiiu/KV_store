from dataclasses import asdict, dataclass
import hashlib
import re
from typing import Optional
import uuid


TOKEN_RE = re.compile(r"[\u4e00-\u9fff]|[A-Za-z0-9_]+|[^\s]", re.UNICODE)
SENTENCE_RE = re.compile(r"(?<=[.!?。！？])\s+|\n+")


def token_count(text):
    return len(TOKEN_RE.findall(text or ""))


@dataclass
class PaperChunk:
    id: str
    paper_id: str
    parent_id: str
    ordinal: int
    title: str
    section: str
    content_type: str
    page_start: Optional[int]
    page_end: Optional[int]
    text: str
    token_count: int

    def payload(self):
        return asdict(self)

    def embedding_text(self):
        return f"Paper: {self.title}\nSection: {self.section}\n{self.text}"


class PaperChunker:
    def __init__(self, target_tokens=380, max_tokens=480, overlap_tokens=60):
        self.target_tokens = int(target_tokens)
        self.max_tokens = int(max_tokens)
        self.overlap_tokens = int(overlap_tokens)
        if not 0 <= self.overlap_tokens < self.target_tokens <= self.max_tokens:
            raise ValueError("invalid paper chunk limits")

    def chunk(self, paper_id, paper):
        chunks = []
        ordinal = 0
        for section_index, section in enumerate(paper.sections):
            parent_id = f"{paper_id}:section:{section_index}"
            for part in self._split(section.text):
                digest = hashlib.sha1(
                    f"{paper_id}|{section.title}|{ordinal}|{part}".encode("utf-8")
                ).hexdigest()[:16]
                point_id = str(uuid.uuid5(uuid.NAMESPACE_URL, f"research-chunk:{paper_id}:{digest}"))
                chunks.append(
                    PaperChunk(
                        id=point_id,
                        paper_id=paper_id,
                        parent_id=parent_id,
                        ordinal=ordinal,
                        title=paper.title,
                        section=section.title,
                        content_type=section.content_type,
                        page_start=section.page_start,
                        page_end=section.page_end,
                        text=part,
                        token_count=token_count(part),
                    )
                )
                ordinal += 1
        return chunks

    def _split(self, text):
        units = []
        for sentence in SENTENCE_RE.split((text or "").strip()):
            sentence = sentence.strip()
            if not sentence:
                continue
            if token_count(sentence) <= self.max_tokens:
                units.append(sentence)
            else:
                units.extend(self._split_long(sentence))

        chunks = []
        pending = []
        for unit in units:
            candidate = " ".join(pending + [unit])
            if pending and token_count(candidate) > self.max_tokens:
                chunks.append(" ".join(pending))
                pending = self._tail_for_overlap(pending)
            pending.append(unit)
            if token_count(" ".join(pending)) >= self.target_tokens:
                chunks.append(" ".join(pending))
                pending = self._tail_for_overlap(pending)
        if pending:
            final = " ".join(pending)
            if not chunks or final != chunks[-1]:
                chunks.append(final)
        return chunks

    def _split_long(self, text):
        tokens = TOKEN_RE.findall(text)
        return [" ".join(tokens[start:start + self.max_tokens]) for start in range(0, len(tokens), self.max_tokens)]

    def _tail_for_overlap(self, units):
        tail = []
        count = 0
        for unit in reversed(units):
            value = token_count(unit)
            if tail and count + value > self.overlap_tokens:
                break
            tail.insert(0, unit)
            count += value
        return tail
