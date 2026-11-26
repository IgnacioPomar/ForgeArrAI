<script setup lang="ts">
import { ref, watch } from 'vue'
import { api } from '../api'
import { checkModeLabel, cleanupLabel, dateTime, mergeOperationLabel, mergeOutcomeLabel, shortSha } from '../format'
import type { StoryView, MergeReport } from '../types'
import Markdown from './Markdown.vue'

// Merge reports of the story: one per squash, repair, integration and
// cleanup, including failed, cancelled or empty ones. The content is built
// by the platform; what an agent said is shown apart and marked as such.
const props = defineProps<{ story: StoryView; reloadKey: string }>()
const reports = ref<MergeReport[] | null>(null)
const error = ref('')
const open = ref('')

async function load() {
  try {
    reports.value = await api.mergeReports(props.story.id)
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
}
watch(() => [props.story.id, props.reloadKey], load, { immediate: true })

// A report with checks skipped by urgency is never green.
const skipped = (r: MergeReport) => !!r.content.checks?.some((c) => c.mode === 'skipped_urgent')
// Integrated despite failed checks: never green either.
const overridden = (r: MergeReport) => !!r.content.override
const tone = (r: MergeReport) => (skipped(r) || overridden(r) ? 'warn' : ['published', 'integrated', 'cleaned'].includes(r.outcome ?? '') ? 'ok' : ['failed', 'stale'].includes(r.outcome ?? '') ? 'bad' : '')

async function download(r: MergeReport) {
  try {
    const url = URL.createObjectURL(new Blob([await api.mergeReportMd(r.id)], { type: 'text/markdown' }))
    const a = document.createElement('a')
    a.href = url
    a.download = `merge-report-${r.id}.md`
    a.click()
    URL.revokeObjectURL(url)
  } catch (e) {
    error.value = (e as Error).message
  }
}
</script>

<template>
  <section class="card stack" style="margin-top: 12px">
    <div class="row spread">
      <h3>Informes de mergeado</h3>
      <span v-if="story.cleanup" class="small">
        Limpieza de la copia local:
        <span class="badge" :class="{ ok: story.cleanup.state === 'done', bad: story.cleanup.state === 'failed' }">{{ cleanupLabel[story.cleanup.state] ?? story.cleanup.state }}</span>
        <span v-if="story.cleanup.error" class="muted"> {{ story.cleanup.error }}</span>
      </span>
    </div>
    <div v-if="error" class="alert bad">{{ error }}</div>
    <p v-if="reports && !reports.length" class="muted small">Todavía no hay operaciones sobre las ramas de la historia.</p>
    <div v-for="r in reports ?? []" :key="r.id" class="report">
      <div class="row spread">
        <div>
          <strong>{{ mergeOperationLabel[r.operation] ?? r.operation }}</strong>
          <span v-if="r.content.task"> · {{ r.content.task.title }}</span>
          <span class="badge" :class="tone(r)" style="margin-left: 6px">{{ mergeOutcomeLabel[r.outcome ?? ''] ?? r.outcome }}</span>
          <span v-if="r.status === 'provisional'" class="badge">provisional</span>
          <span v-if="skipped(r)" class="badge warn">pruebas omitidas por urgencia</span>
          <span v-if="overridden(r)" class="badge warn">integrada ignorando comprobaciones fallidas</span>
        </div>
        <div class="row small">
          <span class="muted">{{ dateTime(r.created_at) }}</span>
          <button class="link small" @click="open = open === r.id ? '' : r.id">{{ open === r.id ? 'Ocultar' : 'Ver' }}</button>
          <button class="link small" @click="download(r)">Markdown</button>
        </div>
      </div>
      <div v-if="open === r.id" class="stack detail">
        <p class="small">
          {{ r.content.target_modified ? `Modificó ${r.content.target}.` : 'No modificó la rama destino.' }}
          {{ r.content.local_only ? 'Operación local: sin push ni despliegue.' : '' }}
          <span v-if="r.content.reason"> {{ r.content.reason }}</span>
        </p>
        <p v-if="r.content.into_branch" class="small">Publicada en la rama de la Task <span class="mono">{{ r.content.into_branch }}</span> (la historia no se mueve).</p>
        <dl class="kv small mono">
          <template v-for="(sha, k) in r.content.shas" :key="k"><template v-if="sha"><dt>{{ k }}</dt><dd>{{ k === 'private_ref' ? sha : shortSha(sha as string) }}</dd></template></template>
        </dl>
        <table v-if="r.content.checks?.length" class="small">
          <thead><tr><th>Check</th><th>Tipo</th><th>Estado</th><th>Cómo</th><th>Árbol</th></tr></thead>
          <tbody>
            <tr v-for="c in r.content.checks" :key="c.id + c.scope">
              <td>{{ c.id }}</td><td>{{ c.type }}</td><td>{{ c.status }}</td>
              <td :class="{ warn: c.mode === 'skipped_urgent' }">{{ checkModeLabel[c.mode] ?? c.mode }}</td>
              <td class="mono">{{ shortSha(c.tree) }}</td>
            </tr>
          </tbody>
        </table>
        <div v-if="r.content.override" class="alert warn small stack">
          <div><strong>{{ r.content.override.by || 'Una persona' }}</strong> integró el candidato el {{ dateTime(r.content.override.at) }} aunque la operación había fallado<template v-if="r.content.override.checks?.length">: <span class="mono">{{ r.content.override.checks.join(', ') }}</span>. Siguen fallidas; no cuentan como superadas</template>.</div>
          <div>Motivo: {{ r.content.override.reason }}</div>
          <pre v-if="r.content.override.failure" class="mono" style="white-space: pre-wrap">{{ r.content.override.failure }}</pre>
        </div>
        <div v-if="r.content.urgency?.enabled" class="alert warn small">Urgencia activa<template v-if="r.content.urgency.by"> · {{ r.content.urgency.by }}</template><template v-if="r.content.urgency.at"> · {{ dateTime(r.content.urgency.at) }}</template></div>
        <div v-if="r.content.cleaned?.length" class="small"><strong>Eliminado</strong><ul><li v-for="c in r.content.cleaned" :key="c" class="mono">{{ c }}</li></ul></div>
        <div v-if="r.content.kept?.length" class="small"><strong>Conservado</strong><ul><li v-for="c in r.content.kept" :key="c" class="mono">{{ c }}</li></ul></div>
        <ul v-if="r.content.warnings?.length" class="small"><li v-for="w in r.content.warnings" :key="w">{{ w }}</li></ul>
        <div v-if="r.content.comments?.length" class="small">
          <strong>Comentarios</strong>
          <ul><li v-for="m in r.content.comments" :key="m.id"><span class="muted">{{ m.author || 'una persona' }} · {{ dateTime(m.created_at) }}<template v-if="m.kind === 'override_reason'"> · motivo para ignorar las comprobaciones</template>:</span> {{ m.body }}</li></ul>
        </div>
        <div v-if="r.narrative" class="small">
          <strong>Narrativa del agente (no verificada)</strong>
          <Markdown :source="r.narrative" />
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.report { border-top: 1px solid var(--border, #ddd); padding-top: 8px; }
.detail { margin-top: 8px; }
</style>
