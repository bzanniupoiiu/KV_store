import axios from 'axios'

const researchClient = axios.create({
  baseURL: import.meta.env.VITE_RAG_API_URL || '/research-api',
  timeout: 180000,
})

export interface Paper {
  id: string
  title: string
  authors: string[]
  doi: string
  filename: string
  status: string
  chunk_count: number
  updated_at: number
}

export interface IngestJob {
  id: string
  filename: string
  status: 'PENDING' | 'PARSING' | 'EMBEDDING' | 'INDEXING' | 'READY' | 'FAILED'
  progress: number
  paper_id?: string
  error?: string
}

export interface EvidenceSource {
  citation_id: string
  chunk_id: string
  paper_id: string
  paper_title: string
  section: string
  content_type: string
  page_start?: number
  page_end?: number
  text: string
  dense_score: number
  rerank_score: number
}

export interface EvidenceResponse {
  question: string
  answerable: boolean
  reason?: string
  retrieved_count: number
  sources: EvidenceSource[]
}

export async function listResearchPapers() {
  const { data } = await researchClient.get<{ papers: Paper[] }>('/v1/papers')
  return data.papers
}

export async function uploadResearchPaper(file: File) {
  const body = new FormData()
  body.append('file', file)
  const { data } = await researchClient.post<{ job_id: string }>('/v1/papers', body)
  return data.job_id
}

export async function getIngestJob(jobId: string) {
  const { data } = await researchClient.get<IngestJob>(`/v1/ingest-jobs/${jobId}`)
  return data
}

export async function fetchResearchEvidence(question: string) {
  const { data } = await researchClient.post<EvidenceResponse>('/internal/v1/evidence', {
    question,
    top_k: 20,
    evidence_top_k: 6,
  })
  return data
}
