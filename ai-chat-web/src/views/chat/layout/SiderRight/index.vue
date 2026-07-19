<script setup lang="ts">
import type { CSSProperties } from 'vue'
import { computed, onMounted, ref, watch } from 'vue'
import { NButton, NLayoutSider, NProgress, NScrollbar, NSpin, NTag, useMessage } from 'naive-ui'
import { storeToRefs } from 'pinia'
import { SvgIcon } from '@/components/common'
import { useBasicLayout } from '@/hooks/useBasicLayout'
import { useAppStore, useResearchStore } from '@/store'

const appStore = useAppStore()
const researchStore = useResearchStore()
const message = useMessage()
const { isMobile } = useBasicLayout()
const { papers, evidence, evidenceQuestion, answerable, retrievedCount, loadingPapers, retrieving, uploading, activeJob, error } = storeToRefs(researchStore)

const activeTab = ref<'library' | 'evidence'>('library')
const fileInput = ref<HTMLInputElement | null>(null)
const collapsed = computed(() => appStore.siderCollapsed)

const panelStyle = computed<CSSProperties>(() => isMobile.value
  ? { position: 'fixed', zIndex: 50, width: 'min(92vw, 360px)', right: 0, top: 0, bottom: 0 }
  : {})

const readyPapers = computed(() => papers.value.filter(paper => paper.status === 'READY').length)

function pageLabel(start?: number, end?: number) {
  if (!start)
    return '页码待校验'
  return end && end !== start ? `pp. ${start}-${end}` : `p. ${start}`
}

function formatScore(value?: number) {
  return typeof value === 'number' ? value.toFixed(3) : '-'
}

function openFilePicker() {
  fileInput.value?.click()
}

async function handleFile(event: Event) {
  const input = event.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file)
    return
  if (file.type !== 'application/pdf' && !file.name.toLowerCase().endsWith('.pdf')) {
    message.error('仅支持 PDF 论文')
    return
  }
  await researchStore.upload(file)
  if (!researchStore.error)
    message.success('论文已完成解析和索引')
}

function closePanel() {
  appStore.setSiderCollapsed(true)
}

watch(isMobile, value => appStore.setSiderCollapsed(value), { immediate: true })
watch(evidenceQuestion, value => value && (activeTab.value = 'evidence'))
onMounted(() => researchStore.loadPapers())
</script>

<template>
  <NLayoutSider
    v-if="!isMobile || !collapsed"
    bordered
    position="static"
    placement="right"
    collapse-mode="transform"
    :collapsed="collapsed"
    :collapsed-width="0"
    :width="360"
    :style="panelStyle"
    class="research-sider"
  >
    <aside class="flex h-full flex-col bg-[#fbfcfa] dark:bg-[#171a19]">
      <header class="border-b border-[#d9ded9] px-5 pb-4 pt-5 dark:border-neutral-700">
        <div class="flex items-start justify-between gap-3">
          <div class="min-w-0">
            <p class="text-xs font-semibold uppercase text-[#8b3a47]">
              Research workspace
            </p>
            <h2 class="mt-1 text-lg font-semibold text-[#18211d] dark:text-neutral-100">
              SCI 论文知识库
            </h2>
          </div>
          <button
            v-if="isMobile"
            class="flex h-9 w-9 items-center justify-center text-[#59635d]"
            title="关闭论文面板"
            @click="closePanel"
          >
            <SvgIcon icon="ri:close-line" class="text-xl" />
          </button>
        </div>

        <div class="mt-4 grid grid-cols-2 gap-px overflow-hidden rounded-md border border-[#d9ded9] bg-[#d9ded9] dark:border-neutral-700 dark:bg-neutral-700">
          <div class="bg-white px-3 py-2 dark:bg-[#202422]">
            <span class="block text-lg font-semibold text-[#183b35] dark:text-[#75b8a9]">{{ readyPapers }}</span>
            <span class="text-xs text-[#69736d]">已索引论文</span>
          </div>
          <div class="bg-white px-3 py-2 dark:bg-[#202422]">
            <span class="block text-lg font-semibold text-[#8b3a47]">{{ researchStore.totalChunks }}</span>
            <span class="text-xs text-[#69736d]">结构化片段</span>
          </div>
        </div>
      </header>

      <div class="px-5 py-4">
        <div class="grid grid-cols-2 rounded-md bg-[#e9ece8] p-1 dark:bg-[#292e2b]" role="tablist">
          <button
            class="h-8 text-sm font-medium transition"
            :class="activeTab === 'library' ? 'rounded bg-white text-[#183b35] shadow-sm dark:bg-[#171a19] dark:text-[#75b8a9]' : 'text-[#69736d]'"
            role="tab"
            @click="activeTab = 'library'"
          >
            文献库
          </button>
          <button
            class="h-8 text-sm font-medium transition"
            :class="activeTab === 'evidence' ? 'rounded bg-white text-[#8b3a47] shadow-sm dark:bg-[#171a19]' : 'text-[#69736d]'"
            role="tab"
            @click="activeTab = 'evidence'"
          >
            检索证据
          </button>
        </div>
      </div>

      <div v-if="error" class="mx-5 mb-3 rounded-md border border-[#d8a6ad] bg-[#fff6f7] px-3 py-2 text-xs text-[#8b3a47]">
        {{ error }}
      </div>

      <template v-if="activeTab === 'library'">
        <div class="px-5 pb-4">
          <input ref="fileInput" type="file" accept="application/pdf,.pdf" class="hidden" @change="handleFile">
          <NButton block type="primary" :loading="uploading" color="#183b35" @click="openFilePicker">
            <template #icon><SvgIcon icon="ri:file-upload-line" /></template>
            导入 PDF 论文
          </NButton>
          <div v-if="activeJob && !['READY', 'FAILED'].includes(activeJob.status)" class="mt-3">
            <div class="mb-1 flex justify-between text-xs text-[#69736d]">
              <span>{{ activeJob.status }}</span>
              <span>{{ activeJob.progress }}%</span>
            </div>
            <NProgress type="line" :percentage="activeJob.progress" :show-indicator="false" color="#b47b33" />
          </div>
        </div>

        <NScrollbar class="min-h-0 flex-1 px-5 pb-5">
          <div v-if="loadingPapers" class="flex justify-center py-10"><NSpin size="small" /></div>
          <div v-else-if="!papers.length" class="border-t border-[#d9ded9] py-10 text-center text-sm text-[#7b847e]">
            尚未导入 PDF 论文
          </div>
          <article v-for="paper in papers" :key="paper.id" class="paper-row border-t border-[#d9ded9] py-4 dark:border-neutral-700">
            <div class="flex items-start gap-3">
              <div class="mt-0.5 flex h-9 w-9 flex-none items-center justify-center rounded bg-[#edf3f0] text-[#183b35] dark:bg-[#23302c] dark:text-[#75b8a9]">
                <SvgIcon icon="ri:article-line" class="text-lg" />
              </div>
              <div class="min-w-0 flex-1">
                <h3 class="line-clamp-2 text-sm font-semibold leading-5 text-[#202722] dark:text-neutral-100" :title="paper.title">
                  {{ paper.title }}
                </h3>
                <p class="mt-1 truncate text-xs text-[#69736d]">
                  {{ paper.authors.join(', ') || paper.filename }}
                </p>
                <div class="mt-2 flex items-center gap-2 text-xs text-[#69736d]">
                  <NTag size="small" :bordered="false" type="success">{{ paper.status }}</NTag>
                  <span>{{ paper.chunk_count }} chunks</span>
                  <span v-if="paper.doi" class="truncate">DOI {{ paper.doi }}</span>
                </div>
              </div>
            </div>
          </article>
        </NScrollbar>
      </template>

      <template v-else>
        <div v-if="evidenceQuestion" class="mx-5 mb-3 border-l-2 border-[#8b3a47] pl-3">
          <p class="line-clamp-2 text-sm font-medium text-[#303833] dark:text-neutral-200">{{ evidenceQuestion }}</p>
          <p class="mt-1 text-xs text-[#69736d]">
            Top-20 召回 {{ retrievedCount }} 条 · {{ answerable ? '证据门控通过' : '证据不足' }}
          </p>
        </div>
        <NScrollbar class="min-h-0 flex-1 px-5 pb-5">
          <div v-if="retrieving" class="flex justify-center py-10"><NSpin size="small" /></div>
          <div v-else-if="!evidence.length" class="border-t border-[#d9ded9] py-10 text-center text-sm text-[#7b847e]">
            当前问题没有可引用证据
          </div>
          <article v-for="source in evidence" :key="source.chunk_id" class="border-t border-[#d9ded9] py-4 dark:border-neutral-700">
            <div class="flex items-center justify-between gap-2">
              <NTag
                size="small"
                :bordered="false"
                :color="{ color: '#8b3a47', textColor: '#ffffff' }"
              >{{ source.citation_id }}</NTag>
              <span class="text-xs text-[#69736d]">{{ pageLabel(source.page_start, source.page_end) }}</span>
            </div>
            <h3 class="mt-2 line-clamp-2 text-sm font-semibold text-[#202722] dark:text-neutral-100">{{ source.paper_title }}</h3>
            <p class="mt-1 text-xs font-medium text-[#2f6b5d]">{{ source.section }}</p>
            <p class="mt-2 line-clamp-5 text-xs leading-5 text-[#58615b] dark:text-neutral-300">{{ source.text }}</p>
            <div class="mt-2 flex gap-3 text-xs text-[#7b847e]">
              <span>Dense {{ formatScore(source.dense_score) }}</span>
              <span>Rerank {{ formatScore(source.rerank_score) }}</span>
            </div>
          </article>
        </NScrollbar>
      </template>
    </aside>
  </NLayoutSider>
  <div v-if="isMobile && !collapsed" class="fixed inset-0 z-40 bg-black/35" @click="closePanel" />
</template>

<style scoped>
.research-sider {
  border-color: #d9ded9;
}

.paper-row:first-child {
  border-top: 0;
}

.line-clamp-2,
.line-clamp-5 {
  display: -webkit-box;
  overflow: hidden;
  -webkit-box-orient: vertical;
}

.line-clamp-2 {
  -webkit-line-clamp: 2;
}

.line-clamp-5 {
  -webkit-line-clamp: 5;
}
</style>
