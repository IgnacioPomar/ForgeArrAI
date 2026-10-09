<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import { api } from '../api'
import type { RunEvent } from '../types'

const props = defineProps<{ runId: string }>()
const emit = defineEmits<{ done: [] }>()

const events = ref<RunEvent[]>([])
const done = ref(false)
const raw = ref(false)
const showSubagents = ref(true)
const follow = ref(true)
const error = ref('')
const box = ref<HTMLElement | null>(null)
let cursor = 0
let timer: number | undefined

async function poll() {
  try {
    for (;;) {
      const page = await api.runEvents(props.runId, cursor, 1000)
      events.value.push(...page.events)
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
  const base = { key: e.id, stream: e.stream, sub: false }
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
      push('runner', `▶ ${ev.invocation}${ev.session_id ? ` · sesión ${ev.session_id}` : ''}${ev.resume ? ' · resume' : ''}${ev.model ? ` · ${ev.model}` : ''}`)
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

const rows = computed(() => events.value.flatMap(rowsOf).filter((r) => showSubagents.value || !r.sub))

watch(() => events.value.length, async () => {
  if (!follow.value) return
  await nextTick()
  box.value?.scrollTo({ top: box.value.scrollHeight })
})
</script>

<template>
  <div>
    <div class="row spread small" style="margin-bottom: 8px">
      <span class="muted">{{ events.length }} líneas<template v-if="!done"> · actualizando…</template></span>
      <div class="row">
        <label class="row"><input v-model="showSubagents" type="checkbox" /> subagentes</label>
        <label class="row"><input v-model="follow" type="checkbox" /> seguir</label>
        <label class="row"><input v-model="raw" type="checkbox" /> JSON en bruto</label>
      </div>
    </div>
    <div v-if="error" class="alert bad">{{ error }}</div>
    <div ref="box" class="transcript">
      <template v-if="raw">
        <div v-for="e in events" :key="e.id" class="raw"><span class="muted">{{ e.stream }}#{{ e.attempt }}.{{ e.seq }}</span> {{ e.line }}</div>
      </template>
      <template v-else>
        <div v-for="r in rows" :key="r.key" class="line" :class="[r.kind, { sub: r.sub }]">{{ r.text }}</div>
        <p v-if="!rows.length" class="muted">Sin eventos todavía.</p>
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
.raw { white-space: pre-wrap; overflow-wrap: anywhere; padding: 2px 0; border-bottom: 1px solid var(--border); }
</style>
