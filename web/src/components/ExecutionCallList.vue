<script setup lang="ts">
import { computed, reactive } from 'vue'
import { roundsOfExecution } from '../callList'
import { UNTRACKED_TEXT, commandFailed, commandResultText, durationText } from '../trace'
import { dateTime } from '../format'
import type { ExecutionView, TraceCall, TraceCommand } from '../types'
import CallRow from './CallRow.vue'
import Transcript from './Transcript.vue'

// The calls and commands of one task, by round: implementer, tests and
// adversary in the order they ran. The step in progress comes open and live.
// Without any the task predates the traceability.
const props = defineProps<{ calls: TraceCall[]; commands?: TraceCommand[]; task?: ExecutionView | null; emptyText?: string }>()
const emit = defineEmits<{ 'task-changed': [task: ExecutionView] }>()

const rounds = computed(() => roundsOfExecution(props.calls, props.commands ?? []))
const openCmd = reactive<Record<number, boolean>>({})
</script>

<template>
  <p v-if="!calls.length && !commands?.length" class="small muted">{{ emptyText ?? UNTRACKED_TEXT }}</p>
  <div v-else class="stack">
    <section v-for="g in rounds" :key="g.key" class="round">
      <h4 v-if="rounds.length > 1 || g.round != null" class="small muted">{{ g.label }}</h4>
      <ul class="calls">
        <template v-for="e in g.entries" :key="e.kind === 'call' ? `c${e.call.id}` : `k${e.command.id}`">
          <CallRow v-if="e.kind === 'call'" :call="e.call" :task="task" :chat="null" :busy="false" @task-changed="emit('task-changed', $event)" />
          <li v-else class="command">
            <div class="row head clickable" @click="openCmd[e.command.id] = !openCmd[e.command.id]">
              <span class="muted">{{ openCmd[e.command.id] ? '▾' : '▸' }}</span>
              <span class="badge">Comando</span>
              <code class="small mono">{{ e.command.command }}</code>
              <span class="badge" :class="commandFailed(e.command) ? 'bad' : 'ok'">{{ commandResultText(e.command) }}</span>
              <span class="small muted">{{ e.command.ended_at ? durationText(new Date(e.command.ended_at).getTime() - new Date(e.command.started_at).getTime()) : '—' }}</span>
            </div>
            <div v-if="openCmd[e.command.id]" class="card">
              <div class="small muted">{{ dateTime(e.command.started_at) }} · {{ e.command.step_id }}<template v-if="e.command.dir"> · {{ e.command.dir }}</template></div>
              <pre v-if="e.command.diagnostic" class="mono small diag">{{ e.command.diagnostic }}</pre>
              <Transcript :attempt="{ executionId: e.command.task_id || '', attemptId: e.command.step_attempt_id }" />
            </div>
          </li>
        </template>
      </ul>
    </section>
  </div>
</template>

<style scoped>
.calls { list-style: none; padding: 0; margin: 0; }
.round h4 { margin: 4px 0; }
.command { margin-bottom: 8px; }
.head { gap: 8px; flex-wrap: wrap; align-items: center; cursor: pointer; }
.diag { white-space: pre-wrap; }
</style>
