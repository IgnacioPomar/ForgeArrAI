<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { api } from '../api'
import { dateTime } from '../format'
import { listedReports, selectReport } from '../reportSelect'
import type { ImplementationReport } from '../types'
import Markdown from './Markdown.vue'

// One report per implementation run, newest first; the latest is shown
// unless ?report= picks another. The report of a Task is shown, labelled as
// such, only when ?report= asks for it. reloadKey changes when a run ends.
const props = defineProps<{ storyId: string; reloadKey: string }>()
const route = useRoute()
const reports = ref<ImplementationReport[] | null>(null)
const selected = ref('')
const error = ref('')

const outcomeLabel: Record<string, string> = { delivered: 'entregado', failed: 'fallido' }

async function load() {
  try {
    reports.value = await api.reports(props.storyId)
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
    return
  }
  const wanted = typeof route.query.report === 'string' ? route.query.report : ''
  selected.value = selectReport(reports.value, wanted, selected.value)
  // Links from a run point at #informe; the section exists only now.
  if (route.hash === '#informe' && !scrolled) {
    scrolled = true
    await nextTick()
    document.getElementById('informe')?.scrollIntoView()
  }
}
let scrolled = false
watch(() => [props.storyId, props.reloadKey], load, { immediate: true })
watch(() => route.query.report, (id) => {
  if (typeof id === 'string' && reports.value?.some((r) => r.id === id)) selected.value = id
})

const report = computed(() => reports.value?.find((r) => r.id === selected.value))
const listed = computed(() => listedReports(reports.value ?? [], selected.value))
const taskLabel = (r: ImplementationReport) => (r.task_id ? `Informe de la Task ${r.task_id}` : '')
const label = (r: ImplementationReport) =>
  [taskLabel(r), dateTime(r.created_at), outcomeLabel[r.outcome] ?? r.outcome].filter(Boolean).join(' · ')
</script>

<template>
  <section id="informe" class="card stack" style="margin-top: 12px">
    <div class="row spread">
      <h3>Informe de implementación</h3>
      <select v-if="listed.length > 1" v-model="selected" title="Versión del informe (una por ejecución)">
        <option v-for="r in listed" :key="r.id" :value="r.id">{{ label(r) }}</option>
      </select>
    </div>
    <div v-if="error" class="alert bad">{{ error }}</div>
    <p v-else-if="!reports" class="muted">Cargando…</p>
    <p v-else-if="!report" class="muted">Sin informe disponible.</p>
    <template v-else>
      <div class="row small muted">
        <span class="badge" :class="report.outcome === 'delivered' ? 'ok' : 'bad'">{{ outcomeLabel[report.outcome] ?? report.outcome }}</span>
        <span v-if="report.task_id" class="badge">{{ taskLabel(report) }}</span>
        <span>{{ dateTime(report.created_at) }}</span>
        <router-link :to="`/runs/${report.run_id}`">Ver ejecución {{ report.run_id }}</router-link>
      </div>
      <Markdown :source="report.content_md" />
    </template>
  </section>
</template>
