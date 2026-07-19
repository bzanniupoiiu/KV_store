import { defineStore } from 'pinia'
import type { EvidenceSource, IngestJob, Paper } from '@/api/research'
import {
  fetchResearchEvidence,
  getIngestJob,
  listResearchPapers,
  uploadResearchPaper,
} from '@/api/research'

const terminalJobStates = new Set(['READY', 'FAILED'])

function sleep(delay: number) {
  return new Promise(resolve => setTimeout(resolve, delay))
}

export const useResearchStore = defineStore('research-store', {
  state: () => ({
    papers: [] as Paper[],
    evidence: [] as EvidenceSource[],
    evidenceQuestion: '',
    answerable: false,
    retrievedCount: 0,
    loadingPapers: false,
    retrieving: false,
    uploading: false,
    activeJob: null as IngestJob | null,
    error: '',
  }),

  getters: {
    totalChunks: state => state.papers.reduce((sum, paper) => sum + paper.chunk_count, 0),
  },

  actions: {
    async loadPapers() {
      this.loadingPapers = true
      this.error = ''
      try {
        this.papers = await listResearchPapers()
      }
      catch (error: any) {
        this.error = error?.response?.data?.detail || '文献服务未连接'
      }
      finally {
        this.loadingPapers = false
      }
    },

    async upload(file: File) {
      this.uploading = true
      this.error = ''
      try {
        const jobId = await uploadResearchPaper(file)
        await this.pollJob(jobId)
      }
      catch (error: any) {
        this.error = error?.response?.data?.detail || 'PDF 上传失败'
      }
      finally {
        this.uploading = false
      }
    },

    async pollJob(jobId: string) {
      for (let attempt = 0; attempt < 600; attempt += 1) {
        this.activeJob = await getIngestJob(jobId)
        if (terminalJobStates.has(this.activeJob.status)) {
          if (this.activeJob.status === 'READY')
            await this.loadPapers()
          else
            this.error = this.activeJob.error || '论文入库失败'
          return
        }
        await sleep(1500)
      }
      this.error = '论文入库超时，请检查知识服务日志'
    },

    async retrieve(question: string) {
      this.retrieving = true
      this.error = ''
      this.evidenceQuestion = question
      try {
        const result = await fetchResearchEvidence(question)
        this.answerable = result.answerable
        this.retrievedCount = result.retrieved_count
        this.evidence = result.sources
      }
      catch (error: any) {
        this.answerable = false
        this.retrievedCount = 0
        this.evidence = []
        this.error = error?.response?.data?.detail || '证据检索失败'
      }
      finally {
        this.retrieving = false
      }
    },
  },
})
