<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { api } from '../api'
import StatusBadge from '../components/StatusBadge.vue'
import Transcript from '../components/Transcript.vue'
import { dateTime, duration, integrationText, money, shortSha } from '../format'
import type { RunDetail } from '../types'

const props = defineProps<{ id: string }>()
const run = ref<RunDetail | null>(null)
const error = ref('')
const tab = ref<'result' | 'transcript' | 'subagents' | 'prompt' | 'input' | 'output'>('transcript')
let timer: number | undefined

async function load() {
  try {
    const first = !run.value
    run.value = await api.run(props.id)
    // An implementation opens on its result; the transcript loads when asked.
    if (first && run.value.kind === 'implementation') tab.value = 'result'
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
  window.clearTimeout(timer)
  if (!run.value || run.value.status === 'queued' || run.value.status === 'running') timer = window.setTimeout(load, 3000)
}
onMounted(load)
onUnmounted(() => window.clearTimeout(timer))

const active = computed(() => run.value?.status === 'queued' || run.value?.status === 'running')
const impl = computed(() => run.value?.implementation)
const subagents = computed(() => run.value?.subagents ?? [])
const input = computed(() => (run.value?.input ?? {}) as Record<string, unknown>)
const baseRef = computed(() => input.value.base_ref as string | undefined)
const json = (v: unknown) => JSON.stringify(v, null, 2)

async function cancel() {
  try {
    await api.cancelRun(props.id)
    await load()
  } catch (e) {
    error.value = (e as Error).message
  }
}
</script>

<template>
  <div v-if="error && !run" class="alert bad">{{ error }}</div>
  <p v-else-if="!run" class="muted">Cargando…</p>
  <template v-else>
    <p class="row small">
      <router-link :to="`/stories/${run.idea_id}`">← Historia {{ run.idea_id }}</router-link>
      <router-link v-if="impl?.report_id" :to="{ path: `/stories/${run.idea_id}`, query: { report: impl.report_id }, hash: '#informe' }">Informe de implementación</router-link>
      <router-link :to="{ path: '/runs', query: { idea_id: run.idea_id } }">Ejecuciones de agente de la historia</router-link>
      <router-link v-if="run.kind === 'implementation' && run.task_id" :to="`/executions/${run.task_id}`">Ejecución de la historia {{ run.task_id }}</router-link>
    </p>
    <div class="row spread">
      <h1>{{ run.kind === 'plan' ? `Ronda ${run.round} del planificador` : run.kind === 'review' ? `Revisión adversaria del plan v${run.plan_version}` : `Implementación #${run.round} del plan v${run.plan_version}` }}</h1>
      <div class="row">
        <StatusBadge :status="run.status" kind="run" />
        <button v-if="active" class="danger small" :disabled="run.cancel_requested" @click="cancel">{{ run.cancel_requested ? 'Cancelación solicitada' : 'Cancelar' }}</button>
      </div>
    </div>
    <div v-if="run.error_kind" class="alert bad" style="margin: 8px 0"><strong>{{ run.error_kind }}</strong>: {{ run.message }}</div>
    <div v-if="run.fallback" class="alert warn" style="margin: 8px 0">{{ run.fallback }} — se usó una sesión nueva con el contexto completo.</div>

    <div v-if="run.kind !== 'implementation'" class="card">
      <dl class="kv">
        <dt>Ejecución</dt><dd class="mono">{{ run.id }} · intento {{ run.attempt }}</dd>
        <dt>Proveedor / modelo</dt><dd>{{ run.provider }} · <span class="mono">{{ run.model || 'predeterminado' }}</span></dd>
        <dt>Modelos usados</dt><dd class="mono">{{ run.models_used?.join(', ') || '—' }}</dd>
        <template v-if="run.kind === 'plan'">
          <dt>Modo</dt><dd>{{ run.mode }}<template v-if="run.mode_used && run.mode_used !== run.mode"> → {{ run.mode_used }}</template></dd>
          <dt>Sesión</dt><dd class="mono">{{ run.session_id || '—' }}</dd>
        </template>
        <dt>Historia / plan</dt><dd>historia v{{ run.idea_version }}<template v-if="run.plan_version"> · plan v{{ run.plan_version }}</template></dd>
        <dt>Commit base</dt><dd class="mono">{{ shortSha(run.base_commit) }}<template v-if="run.branch_head && run.branch_head !== run.base_commit"> (rama en {{ shortSha(run.branch_head) }})</template></dd>
        <dt>Runner</dt><dd>{{ run.runner_id || '—' }}</dd>
        <dt>Coste · duración · turnos</dt><dd>{{ money(run.cost_usd) }} · {{ duration(run.duration_ms) }} · {{ run.num_turns ?? '—' }}</dd>
        <dt>Creada · inicio · fin</dt><dd>{{ dateTime(run.created_at) }} · {{ dateTime(run.started_at) }} · {{ dateTime(run.ended_at) }}</dd>
        <dt>Prompt</dt><dd class="mono small">{{ run.prompt.name }} · {{ run.prompt.sha256.slice(0, 16) }}</dd>
        <dt>Esquema</dt><dd class="mono small">{{ run.schema.name }} · {{ run.schema.sha256.slice(0, 16) }}</dd>
      </dl>
    </div>

    <nav v-if="run.kind === 'implementation'" class="tabs" style="margin-top: 20px">
      <button :class="{ active: tab === 'result' }" @click="tab = 'result'">Resultado</button>
      <button :class="{ active: tab === 'transcript' }" @click="tab = 'transcript'">Transcripción</button>
    </nav>
    <nav v-else class="tabs" style="margin-top: 20px">
      <button :class="{ active: tab === 'transcript' }" @click="tab = 'transcript'">Transcript</button>
      <button v-if="run.kind === 'plan'" :class="{ active: tab === 'subagents' }" @click="tab = 'subagents'">Subagentes ({{ subagents.length }})</button>
      <button :class="{ active: tab === 'prompt' }" @click="tab = 'prompt'">Prompt y esquema</button>
      <button :class="{ active: tab === 'input' }" @click="tab = 'input'">Entrada</button>
      <button :class="{ active: tab === 'output' }" @click="tab = 'output'">Salida y uso</button>
    </nav>

    <div v-if="tab === 'result'" class="card">
      <dl class="kv">
        <dt>Estado</dt><dd><StatusBadge :status="run.status" kind="run" /><template v-if="impl?.task_status"> · ejecución de la historia {{ impl.task_status }}</template></dd>
        <dt>Duración</dt><dd>{{ duration(run.duration_ms) }}</dd>
        <dt>Coste · turnos</dt><dd>{{ money(run.cost_usd) }} · {{ run.num_turns ?? '—' }}</dd>
        <dt>Rama</dt><dd class="mono">{{ impl?.branch || '—' }}<template v-if="impl?.commit"> · {{ shortSha(impl.commit) }}</template></dd>
        <template v-if="impl?.integration || impl?.task_status === 'INTEGRATING'">
          <dt>Integración</dt><dd class="mono">{{ impl?.integration ? integrationText(impl.integration, baseRef) : 'integrando en el repositorio del runner…' }}</dd>
        </template>
        <dt>Error</dt><dd>{{ impl?.error || '—' }}</dd>
        <dt>Informe</dt>
        <dd>
          <router-link v-if="impl?.report_id" :to="{ path: `/stories/${run.idea_id}`, query: { report: impl.report_id }, hash: '#informe' }">Ver informe</router-link>
          <span v-else class="muted">{{ active ? 'Se genera al terminar.' : 'Sin informe disponible.' }}</span>
        </dd>
        <dt>Modelo · runner</dt><dd><span class="mono">{{ run.model || 'predeterminado' }}</span> · {{ run.runner_id || '—' }} · intento {{ run.attempt }}</dd>
        <dt>Ejecución de la historia</dt><dd class="mono"><router-link v-if="run.task_id" :to="`/executions/${run.task_id}`">{{ run.task_id }}</router-link><template v-else>—</template></dd>
        <dt>Creada · inicio · fin</dt><dd>{{ dateTime(run.created_at) }} · {{ dateTime(run.started_at) }} · {{ dateTime(run.ended_at) }}</dd>
      </dl>
    </div>
    <Transcript v-else-if="tab === 'transcript'" :run-id="run.id" @done="load" />
    <div v-else-if="tab === 'subagents'">
      <p v-if="!subagents.length" class="muted">{{ active ? 'Se extraen del transcript al terminar.' : 'No se lanzaron subagentes.' }}</p>
      <div v-for="s in subagents" :key="s.tool_use_id" class="card stack">
        <div class="row">
          <strong class="grow">{{ s.subagent_type }} · {{ s.description }}</strong>
          <span class="badge">{{ s.model || 'modelo desconocido' }}</span>
          <span v-if="s.background" class="badge">segundo plano</span>
          <span v-if="s.status" class="badge" :class="s.status === 'completed' ? 'ok' : ''">{{ s.status }}</span>
        </div>
        <p class="small muted">{{ s.tool_calls }} llamadas<template v-if="s.total_tokens"> · {{ s.total_tokens }} tokens</template><template v-if="s.tools"> · {{ Object.entries(s.tools).map(([k, v]) => `${k}×${v}`).join(', ') }}</template></p>
        <details><summary>Encargo</summary><pre class="json">{{ s.prompt }}</pre></details>
        <details v-if="s.files_read?.length"><summary>Ficheros leídos ({{ s.files_read.length }})</summary><pre class="json">{{ s.files_read.join('\n') }}</pre></details>
        <details v-if="s.commands?.length"><summary>Comandos y búsquedas ({{ s.commands.length }})</summary><pre class="json">{{ s.commands.join('\n') }}</pre></details>
        <details v-if="s.summary"><summary>Resultado</summary><pre class="json">{{ s.summary }}</pre></details>
      </div>
    </div>
    <div v-else-if="tab === 'prompt'" class="stack">
      <h3>{{ run.prompt.name }}</h3>
      <p class="small muted mono">sha256 {{ run.prompt.sha256 }}</p>
      <pre class="json">{{ run.prompt.content }}</pre>
      <h3>{{ run.schema.name }}</h3>
      <p class="small muted mono">sha256 {{ run.schema.sha256 }}</p>
      <pre class="json">{{ run.schema.content }}</pre>
    </div>
    <div v-else-if="tab === 'input'" class="stack">
      <template v-if="typeof input.prompt === 'string'">
        <h3>Mensaje enviado ({{ input.resume ? 'sesión reanudada' : 'sesión nueva' }})</h3>
        <pre class="json">{{ input.prompt }}</pre>
      </template>
      <template v-if="typeof input.stateless_prompt === 'string' && input.resume">
        <h3>Contexto completo (para modo stateless o si falla la reanudación)</h3>
        <pre class="json">{{ input.stateless_prompt }}</pre>
      </template>
      <template v-if="typeof input.input === 'string'">
        <h3>Material fijado para el revisor</h3>
        <pre class="json">{{ input.input }}</pre>
      </template>
      <details><summary>Contexto versionado (JSON)</summary><pre class="json">{{ json(input.context ?? input) }}</pre></details>
    </div>
    <div v-else class="stack">
      <h3>Salida</h3>
      <pre class="json">{{ run.output ? json(run.output) : '—' }}</pre>
      <h3>Uso por invocación</h3>
      <pre class="json">{{ run.usage ? json(run.usage) : '—' }}</pre>
    </div>
  </template>
</template>
