<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { api } from '../api'
import type { RunEvent } from '../types'

const props = defineProps<{ runId: string }>()
// activity carries the time of the newest line, e.g. for "última actividad".
const emit = defineEmits<{ done: []; activity: [ts: string] }>()

const events = ref<RunEvent[]>([])
const done = ref(false)
const raw = ref(false)
const showSubagents = ref(true)
const follow = ref(true)
const selectedUnit = ref('all')
type Origin = 'llm' | 'runner' | 'other'
const selectedOrigin = ref('all')
function originOf(e: RunEvent): Origin {
  if (e.stream === 'claude' || e.stream === 'codex') return 'llm'
  if (['runner', 'tool-stdout', 'tool-stderr'].includes(e.stream)) return 'runner'
  return 'other'
}
function originLabel(origin: Origin): string {
  return origin === 'llm' ? 'LLM' : origin === 'runner' ? 'Runner' : 'Otro'
}
const error = ref('')
const box = ref<HTMLElement | null>(null)
let cursor = 0
let timer: number | undefined

async function poll() {
  try {
    for (;;) {
      const page = await api.runEvents(props.runId, cursor, 1000)
      events.value.push(...page.events)
      if (page.events.length) emit('activity', page.events[page.events.length - 1].ts)
      cursor = page.next
      if (page.done) {
        if (!done.value) emit('done')
        done.value = true
      }
      if (page.events.length < 1000) break
    }
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
  if (!done.value) timer = window.setTimeout(poll, 1500)
}
onMounted(poll)
onUnmounted(() => window.clearTimeout(timer))

interface Row {
  key: number
  kind: string
  sub: boolean
  text: string
  stream: string
  origin: Origin
}

function summarize(input: Record<string, unknown> | undefined): string {
  if (!input) return ''
  for (const k of ['command', 'file_path', 'path', 'pattern', 'description', 'subagent_type']) {
    const v = input[k]
    if (typeof v === 'string') return v.length > 160 ? v.slice(0, 160) + '…' : v
  }
  return ''
}

function rowsOf(e: RunEvent): Row[] {
  const base = { key: e.id, stream: e.stream, sub: false, origin: originOf(e) }
  // Test output is plain text (or go test -json, shown as its output).
  if (e.stream === 'tool-stdout' || e.stream === 'tool-stderr') return toolRows(e, base)
  let ev: any
  try {
    ev = JSON.parse(e.line)
  } catch {
    return e.line.trim() ? [{ ...base, kind: 'plain', text: e.line }] : []
  }
  const sub = !!ev.parent_tool_use_id
  const out: Row[] = []
  const push = (kind: string, text: string) => out.push({ ...base, key: e.id * 100 + out.length, kind, sub, text })
  switch (ev.type) {
    case 'runner':
      if (ev.msg) push('runner', `· ${ev.msg}`)
      else if (ev.command) push('runner', `▶ ${ev.invocation} · $ ${ev.command}`)
      else push('runner', `▶ ${ev.invocation}${ev.session_id ? ` · sesión ${ev.session_id}` : ''}${ev.resume ? ' · resume' : ''}${ev.model ? ` · ${ev.model}` : ''}`)
      break
    case 'system':
      if (ev.subtype === 'init') push('meta', `sesión ${ev.session_id} · modelo ${ev.model} · permisos ${ev.permissionMode ?? '—'}`)
      else if (ev.subtype === 'task_started') push('meta', `subagente ${ev.subagent_type} iniciado${ev.is_backgrounded ? ' (en segundo plano)' : ''}: ${ev.description ?? ''}`)
      else if (ev.subtype === 'task_notification') push('meta', `subagente ${ev.status}: ${(ev.summary ?? '').slice(0, 400)}`)
      break
    case 'assistant':
      for (const c of ev.message?.content ?? []) {
        if (c.type === 'text' && c.text?.trim()) push('text', c.text.trim())
        if (c.type === 'tool_use') push('tool', `${c.name} ${summarize(c.input)}`)
      }
      break
    case 'user':
      for (const c of ev.message?.content ?? []) if (c.type === 'tool_result' && c.is_error) push('error', '⚠ la herramienta devolvió un error')
      break
    case 'result':
      push('result', `■ ${ev.subtype} · ${ev.num_turns} turnos · $${(ev.total_cost_usd ?? 0).toFixed(4)}${ev.structured_output ? ` · ${ev.structured_output.status ?? 'salida estructurada'}` : ''}`)
      break
    // Codex
    case 'thread.started':
      push('meta', `hilo ${ev.thread_id}`)
      break
    case 'item.completed':
      if (ev.item?.type === 'agent_message') push('text', ev.item.text)
      else if (ev.item?.type === 'command_execution') push('tool', `$ ${ev.item.command} → ${ev.item.exit_code}`)
      break
    case 'turn.completed':
      push('result', `■ turno · ${ev.usage?.input_tokens ?? 0} tokens de entrada, ${ev.usage?.output_tokens ?? 0} de salida`)
      break
    case 'turn.failed':
    case 'error':
      push('error', ev.error?.message ?? ev.message ?? e.line)
      break
  }
  return out
}

function toolRows(e: RunEvent, base: Omit<Row, 'kind' | 'text'>): Row[] {
  const kind = e.stream === 'tool-stderr' ? 'stderr' : 'stdout'
  let text = e.line
  if (text.startsWith('{')) {
    try {
      const ev = JSON.parse(text)
      if (typeof ev.Action === 'string') {
        if (ev.Action !== 'output' && ev.Action !== 'build-output') return []
        text = String(ev.Output ?? '').replace(/\n$/, '')
      }
    } catch {
      // not JSON: shown as is
    }
  }
  return text.trim() ? [{ ...base, kind, text }] : []
}

// Task steps have work item ids like T-1234-implement-r0; design runs (plan,
// review) have one item and get no headers.
const stepPattern = /-(?:u(\d+)-)?([a-z][a-z0-9_]*)-r(\d+)$/

function unitOf(e: RunEvent): string {
  return stepPattern.exec(e.work_item_id ?? '')?.[1] ?? ''
}

const units = computed(() => [...new Set(events.value.map(unitOf).filter(Boolean))]
  .sort((a, b) => Number(a) - Number(b)))
const hasGeneralEvents = computed(() => events.value.some(e => !unitOf(e)))
const visibleEvents = computed(() => events.value.filter(e =>
  (selectedUnit.value === 'all' || unitOf(e) === selectedUnit.value)
  && (selectedOrigin.value === 'all' || originOf(e) === selectedOrigin.value)))

function changeUnit() {
  follow.value = false
  box.value?.scrollTo({ top: 0 })
}

function stepHeader(e: RunEvent): string {
  const m = stepPattern.exec(e.work_item_id ?? '')
  return m ? `${m[1] ? `Unidad ${m[1]} · ` : ''}${m[2]} · r${m[3]} · intento ${e.attempt}` : ''
}

// A header row opens every step (and every new attempt of a step).
const rows = computed(() => {
  const out: Row[] = []
  let last = ''
  for (const e of visibleEvents.value) {
    const header = stepHeader(e)
    if (header && header !== last) out.push({ key: -e.id, kind: 'step', sub: false, text: header, stream: e.stream, origin: originOf(e) })
    if (header) last = header
    out.push(...rowsOf(e).filter((r) => showSubagents.value || !r.sub))
  }
  return out
})

watch(() => events.value.length, async () => {
  if (!follow.value) return
  await nextTick()
  box.value?.scrollTo({ top: box.value.scrollHeight })
})
</script>

<template>
  <div>
    <div class="row spread small" style="margin-bottom: 8px">
      <span class="muted">{{ visibleEvents.length }} de {{ events.length }} líneas<template v-if="!done"> · actualizando…</template></span>
      <div class="row">
        <label class="row"><input v-model="showSubagents" type="checkbox" /> subagentes</label>
        <label class="row"><input v-model="follow" type="checkbox" /> seguir</label>
        <label class="row"><input v-model="raw" type="checkbox" /> JSON en bruto</label>
      </div>
    </div>
    <div v-if="units.length" class="row" style="margin-bottom: 8px">
      <label for="transcript-unit">Unidad</label>
      <select id="transcript-unit" v-model="selectedUnit" @change="changeUnit">
        <option value="all">Todas las unidades</option>
        <option v-for="unit in units" :key="unit" :value="unit">Unidad {{ unit }}</option>
        <option v-if="hasGeneralEvents" value="">Pasos generales</option>
      </select>
    </div>
    <div class="row origin-controls" style="margin-bottom: 8px">
      <label>Origen
        <select v-model="selectedOrigin" @change="changeUnit">
          <option value="all">Todos los orígenes</option>
          <option value="llm">LLM · agente y sus herramientas</option>
          <option value="runner">Runner · coordinación y pruebas directas</option>
          <option v-if="events.some(e => originOf(e) === 'other')" value="other">Otros</option>
        </select>
      </label>
      <span class="origin-label origin-llm">LLM</span>
      <span class="origin-label origin-runner">Runner</span>
      <span class="muted small">Los comandos del agente pertenecen a LLM.</span>
    </div>
    <div v-if="error" class="alert bad">{{ error }}</div>
    <div ref="box" class="transcript">
      <template v-if="raw">
        <div v-for="e in visibleEvents" :key="e.id" class="raw" :class="`origin-${originOf(e)}`"><span class="origin-label">{{ originLabel(originOf(e)) }}</span> <span class="muted"><template v-if="e.work_item_id">{{ e.work_item_id }} · </template>{{ e.stream }}#{{ e.attempt }}.{{ e.seq }}</span> {{ e.line }}</div>
      </template>
      <template v-else>
        <div v-for="r in rows" :key="r.key" class="line" :class="[r.kind, `origin-${r.origin}`, { sub: r.sub }]"><span v-if="r.kind !== 'step'" class="origin-label">{{ originLabel(r.origin) }}</span> {{ r.text }}</div>
        <p v-if="!rows.length" class="muted">{{ events.length ? 'Sin eventos con los filtros actuales.' : 'Sin eventos todavía.' }}</p>
      </template>
    </div>
  </div>
</template>

<style scoped>
.transcript { background: var(--surface-2); border-radius: 6px; padding: 10px; max-height: 70vh; overflow: auto; font-family: var(--mono); font-size: 12.5px; }
.line { white-space: pre-wrap; padding: 2px 0; overflow-wrap: anywhere; }
.line.sub { margin-left: 18px; padding-left: 8px; border-left: 2px solid var(--border); color: var(--muted); }
.line.tool { color: var(--accent); }
.line.meta, .line.runner { color: var(--muted); }
.line.result { font-weight: 600; }
.line.error { color: var(--bad); }
.line.text { font-family: system-ui, sans-serif; font-size: 13.5px; }
.line.step { margin: 12px 0 4px; padding: 4px 8px; border-radius: 4px; background: var(--surface); font-weight: 600; }
.line.step:first-child { margin-top: 0; }
.line.stdout { color: var(--text); }
.line.stderr { color: var(--warn); }
.raw { white-space: pre-wrap; overflow-wrap: anywhere; padding: 2px 0; border-bottom: 1px solid var(--border); }
.origin-llm { --origin-color: var(--accent); }
.origin-runner { --origin-color: var(--warn); }
.origin-other { --origin-color: var(--muted); }
.line, .raw { border-left: 3px solid var(--origin-color); padding-left: 8px; }
.line.sub { border-left-color: var(--origin-color); }
.origin-label { color: var(--origin-color); font-family: system-ui, sans-serif; font-size: 11px; font-weight: 700; }
.origin-controls { flex-wrap: wrap; }
</style>
