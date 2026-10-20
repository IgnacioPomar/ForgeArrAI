<script setup lang="ts">
import { reactive } from 'vue'
import { api } from '../api'
import { dateTime } from '../format'
import {
  UNTRACKED_TEXT, commandFailed, commandResultText, costText, durationText, promptBlobSha, refEntries, roleLabel, tokensText,
  transcriptTarget,
} from '../trace'
import type { PromptBlobView, TraceCall, TraceCommand } from '../types'
import Transcript from './Transcript.vue'

// The calls to a model and the commands of one place (a plan version, a turn,
// an attempt), each with its transcript on demand. Without calls nor commands
// the place predates the traceability.
const props = defineProps<{ calls: TraceCall[]; commands?: TraceCommand[]; emptyText?: string }>()

const open = reactive<Record<string, boolean>>({})
const prompts = reactive<Record<string, PromptBlobView | string>>({})

function toggle(key: string) {
  open[key] = !open[key]
}

async function showPrompt(sha: string) {
  if (prompts[sha]) {
    delete prompts[sha]
    return
  }
  prompts[sha] = 'cargando…'
  try {
    prompts[sha] = await api.promptBlob(sha)
  } catch (e) {
    prompts[sha] = e instanceof Error ? e.message : String(e)
  }
}

function blob(sha: string): PromptBlobView | undefined {
  const p = prompts[sha]
  return typeof p === 'object' ? p : undefined
}

function roleClass(role: string): string {
  return role === 'adversary' ? 'warn' : role === 'resolver' ? 'info' : ''
}
</script>

<template>
  <p v-if="!props.calls.length && !props.commands?.length" class="small muted">{{ props.emptyText ?? UNTRACKED_TEXT }}</p>
  <ul v-else class="call-breakdown" style="list-style: none; padding: 0; margin: 0">
    <li v-for="c in props.calls" :key="`c${c.id}`" class="call" :data-role="c.role" style="margin-bottom: 8px">
      <div class="row" style="gap: 8px; flex-wrap: wrap; align-items: center; cursor: pointer" @click="toggle(`c${c.id}`)">
        <span class="badge" :class="roleClass(c.role)">{{ roleLabel(c.role) }}</span>
        <span class="small mono">{{ c.model || c.provider || '—' }}</span>
        <span v-if="c.status !== 'succeeded'" class="badge bad">{{ c.error_kind || c.status }}</span>
        <span class="small">{{ costText(c.cost_usd) }}</span>
        <span class="small" :title="'≈ contenido que entra y sale (método ' + (c.est_method || '—') + '), no tokens facturados'">{{ tokensText(c.tokens) }}</span>
        <span class="small muted">{{ durationText(c.duration_ms) }}<template v-if="c.num_turns != null"> · {{ c.num_turns }} turnos</template></span>
        <span v-if="c.findings_count != null" class="small">{{ c.findings_count }} hallazgos</span>
        <span class="small muted">{{ open[`c${c.id}`] ? '▾' : '▸' }}</span>
      </div>
      <div v-if="open[`c${c.id}`]" class="card" style="margin-top: 4px">
        <div class="small muted">{{ dateTime(c.started_at) }} · {{ c.step_id || c.phase }}<template v-if="c.round != null"> · ronda {{ c.round }}</template></div>
        <div v-if="c.models_used?.length" class="small mono">{{ c.models_used.join(', ') }}</div>
        <div v-if="c.cli_reported" class="small muted">caché: {{ c.tokens.cache_read_tokens }} leídos · {{ c.tokens.cache_creation_tokens }} creados</div>
        <dl v-if="refEntries(c.input_refs).length" class="small" style="margin: 4px 0">
          <template v-for="r in refEntries(c.input_refs)" :key="r.key">
            <dt class="muted" style="display: inline">{{ r.key }}:</dt>
            <dd class="mono" style="display: inline; margin: 0 8px 0 4px">{{ r.value }}</dd>
          </template>
        </dl>
        <div v-if="c.links.prompt" class="small">
          <a href="#" @click.prevent="showPrompt(promptBlobSha(c.links.prompt))">plantilla {{ promptBlobSha(c.links.prompt).slice(0, 10) }}</a>
          <template v-if="blob(promptBlobSha(c.links.prompt))">
            · {{ blob(promptBlobSha(c.links.prompt))!.name }}
            <pre class="mono small" style="white-space: pre-wrap; max-height: 20em; overflow: auto">{{ blob(promptBlobSha(c.links.prompt))!.content }}</pre>
          </template>
          <span v-else-if="prompts[promptBlobSha(c.links.prompt)]" class="muted"> {{ prompts[promptBlobSha(c.links.prompt)] }}</span>
        </div>
        <div v-if="c.links.run || c.links.transcript" class="small">
          <router-link v-if="c.run_id" :to="`/runs/${c.run_id}`">{{ c.run_id }}</router-link>
        </div>
        <Transcript v-if="transcriptTarget(c).attempt" :attempt="transcriptTarget(c).attempt" />
        <Transcript v-else :run-id="c.run_id" />
      </div>
    </li>
    <li v-for="k in props.commands ?? []" :key="`k${k.id}`" class="command" style="margin-bottom: 8px">
      <div class="row" style="gap: 8px; flex-wrap: wrap; align-items: center; cursor: pointer" @click="toggle(`k${k.id}`)">
        <span class="badge">Comando</span>
        <code class="small mono">{{ k.command }}</code>
        <span class="badge" :class="commandFailed(k) ? 'bad' : 'ok'">{{ commandResultText(k) }}</span>
        <span class="small muted">{{ k.ended_at ? durationText(new Date(k.ended_at).getTime() - new Date(k.started_at).getTime()) : '—' }}</span>
        <span class="small muted">{{ open[`k${k.id}`] ? '▾' : '▸' }}</span>
      </div>
      <div v-if="open[`k${k.id}`]" class="card" style="margin-top: 4px">
        <div class="small muted">{{ dateTime(k.started_at) }} · {{ k.step_id }}<template v-if="k.dir"> · {{ k.dir }}</template></div>
        <pre v-if="k.diagnostic" class="mono small" style="white-space: pre-wrap">{{ k.diagnostic }}</pre>
        <Transcript :attempt="{ taskId: k.task_id || '', attemptId: k.step_attempt_id }" />
      </div>
    </li>
  </ul>
</template>
