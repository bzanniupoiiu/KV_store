from dataclasses import dataclass, field
from pathlib import Path
import re
from typing import List, Optional
import xml.etree.ElementTree as ET

import requests


TEI = "{http://www.tei-c.org/ns/1.0}"


@dataclass
class PaperSection:
    title: str
    text: str
    page_start: Optional[int] = None
    page_end: Optional[int] = None
    content_type: str = "section"


@dataclass
class ParsedPaper:
    title: str
    authors: List[str] = field(default_factory=list)
    doi: str = ""
    abstract: str = ""
    sections: List[PaperSection] = field(default_factory=list)


def _clean_text(element):
    if element is None:
        return ""
    return re.sub(r"\s+", " ", " ".join(element.itertext())).strip()


class GrobidClient:
    def __init__(self, base_url="http://127.0.0.1:8070", timeout=180):
        self.base_url = base_url.rstrip("/")
        self.timeout = int(timeout)

    def health(self):
        response = requests.get(f"{self.base_url}/api/isalive", timeout=10)
        response.raise_for_status()
        return response.text.strip().lower() == "true"

    def process_pdf(self, pdf_path):
        path = Path(pdf_path)
        if path.suffix.lower() != ".pdf":
            raise ValueError("knowledge-agent only accepts PDF papers")
        if path.read_bytes()[:5] != b"%PDF-":
            raise ValueError("invalid PDF file signature")

        with path.open("rb") as stream:
            response = requests.post(
                f"{self.base_url}/api/processFulltextDocument",
                files={"input": (path.name, stream, "application/pdf")},
                data={
                    "consolidateHeader": "1",
                    "consolidateCitations": "0",
                    "includeRawAffiliations": "0",
                    "includeRawCitations": "0",
                },
                timeout=self.timeout,
            )
        response.raise_for_status()
        return self.parse_tei(response.text)

    def parse_tei(self, xml_text):
        root = ET.fromstring(xml_text)
        title = _clean_text(root.find(f".//{TEI}titleStmt/{TEI}title")) or "Untitled paper"
        authors = []
        for author in root.findall(f".//{TEI}sourceDesc//{TEI}author"):
            name = _clean_text(author)
            if name:
                authors.append(name)

        doi = ""
        for identifier in root.findall(f".//{TEI}idno"):
            if identifier.attrib.get("type", "").lower() == "doi":
                doi = _clean_text(identifier)
                break

        abstract_parts = [
            _clean_text(item)
            for item in root.findall(f".//{TEI}profileDesc/{TEI}abstract//{TEI}p")
        ]
        abstract = "\n".join(item for item in abstract_parts if item)
        sections = []
        if abstract:
            sections.append(PaperSection("Abstract", abstract, 1, 1, "abstract"))

        body = root.find(f".//{TEI}text/{TEI}body")
        if body is None:
            raise ValueError("GROBID did not return a paper body")

        page = [1]
        for child in list(body):
            if child.tag == f"{TEI}div":
                self._walk_div(child, [], page, sections)
            elif child.tag == f"{TEI}p":
                text = _clean_text(child)
                if text:
                    sections.append(PaperSection("Body", text, page[0], page[0]))

        if not sections:
            raise ValueError("GROBID parsed no usable sections")
        return ParsedPaper(title, authors, doi, abstract, sections)

    def _walk_div(self, div, parents, page, sections):
        heading = _clean_text(div.find(f"{TEI}head"))
        path = parents + ([heading] if heading else [])
        section_title = " / ".join(path) or "Body"
        blocks = []
        start_page = page[0]

        for child in list(div):
            if child.tag == f"{TEI}pb":
                raw = child.attrib.get("n", "")
                page[0] = int(raw) if raw.isdigit() else page[0] + 1
                if not blocks:
                    start_page = page[0]
            elif child.tag == f"{TEI}div":
                if blocks:
                    sections.append(
                        PaperSection(section_title, "\n".join(blocks), start_page, page[0], self._classify(section_title))
                    )
                    blocks = []
                self._walk_div(child, path, page, sections)
                start_page = page[0]
            elif child.tag in (f"{TEI}p", f"{TEI}formula", f"{TEI}figure", f"{TEI}table"):
                text = _clean_text(child)
                if text:
                    blocks.append(text)

        if blocks:
            sections.append(
                PaperSection(section_title, "\n".join(blocks), start_page, page[0], self._classify(section_title))
            )

    @staticmethod
    def _classify(title):
        value = title.lower()
        for content_type, words in {
            "method": ("method", "approach", "architecture", "model"),
            "experiment": ("experiment", "dataset", "implementation"),
            "result": ("result", "ablation", "discussion"),
            "conclusion": ("conclusion",),
            "related_work": ("related work",),
            "introduction": ("introduction",),
        }.items():
            if any(word in value for word in words):
                return content_type
        return "section"
