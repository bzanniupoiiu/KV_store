import unittest

from grobid_client import GrobidClient, PaperSection, ParsedPaper
from paper_chunker import PaperChunker, token_count


TEI_SAMPLE = """<?xml version="1.0" encoding="UTF-8"?>
<TEI xmlns="http://www.tei-c.org/ns/1.0">
  <teiHeader>
    <fileDesc>
      <titleStmt><title>Mamba for Hyperspectral Image Classification</title></titleStmt>
      <sourceDesc><biblStruct><analytic>
        <author><persName><forename>Rao</forename><surname>Yipeng</surname></persName></author>
      </analytic><idno type="DOI">10.1000/example</idno></biblStruct></sourceDesc>
    </fileDesc>
    <profileDesc><abstract><p>We study spectral-spatial modeling.</p></abstract></profileDesc>
  </teiHeader>
  <text><body>
    <div><head>1 Introduction</head><p>Hyperspectral images contain many bands.</p></div>
    <div><head>3 Experiments</head><pb n="5"/><p>The method improves overall accuracy.</p></div>
  </body></text>
</TEI>"""


class PaperPipelineTest(unittest.TestCase):
    def test_grobid_tei_is_parsed_into_structured_sections(self):
        paper = GrobidClient().parse_tei(TEI_SAMPLE)

        self.assertEqual(paper.title, "Mamba for Hyperspectral Image Classification")
        self.assertEqual(paper.doi, "10.1000/example")
        self.assertIn("Rao", paper.authors[0])
        self.assertEqual(paper.sections[0].content_type, "abstract")
        self.assertEqual(paper.sections[-1].content_type, "experiment")
        self.assertEqual(paper.sections[-1].page_start, 5)

    def test_chunker_preserves_paper_section_and_page_metadata(self):
        paper = ParsedPaper(
            title="SCI Paper",
            sections=[
                PaperSection(
                    "Methods",
                    "First method sentence. Second method sentence. Third sentence.",
                    3,
                    4,
                    "method",
                )
            ],
        )
        chunks = PaperChunker(target_tokens=8, max_tokens=12, overlap_tokens=3).chunk(
            "paper-1", paper
        )

        self.assertGreaterEqual(len(chunks), 2)
        self.assertTrue(all(chunk.paper_id == "paper-1" for chunk in chunks))
        self.assertTrue(all(chunk.section == "Methods" for chunk in chunks))
        self.assertTrue(all(chunk.page_start == 3 for chunk in chunks))
        self.assertTrue(all(token_count(chunk.text) <= 12 for chunk in chunks))
        self.assertTrue(all(len(chunk.id) == 36 for chunk in chunks))

    def test_chunk_limits_are_validated(self):
        with self.assertRaises(ValueError):
            PaperChunker(target_tokens=100, max_tokens=80, overlap_tokens=10)


if __name__ == "__main__":
    unittest.main()
