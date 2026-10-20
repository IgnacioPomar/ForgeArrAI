<script setup lang="ts">
import { dateTime } from '../format'
import { attemptOpenFollow, stepOpenFollow } from '../follow'
import type { ProgressCurrent, ProgressStepView, StepAttemptView, TraceCall, TraceCommand } from '../types'
import { forAttempt } from '../trace'
import { attemptBody, attemptOpen, stepEmptyText, stepStatusClass, stepStatusLabel } from '../tasksView'
import CallBreakdown from './CallBreakdown.vue'
import Transcript from './Transcript.vue'

// Steps of a task (scope = its id) or of the final stage (scope = ''), each
// with its foldable attempts. The manual choices live in the parent.
const props = defineProps<{
  steps: ProgressStepView[]
  scope: string
  current?: ProgressCurrent
  following: boolean
  openSteps: Record<string, Record<string, boolean>>
  openAttempts: Record<number, boolean>
  calls?: TraceCall[]
  commands?: TraceCommand[]
}>()
// A manual choice: the parent turns following off.
const emit = defineEmits<{ manual: [] }>()

function stepOpen(s: ProgressStepView): boolean {
  return stepOpenFollow(props.current, props.scope, s.id, props.openSteps[props.scope] ?? {}, props.following)
}
function isAttemptOpen(s: ProgressStepView, a: StepAttemptView): boolean {
  return attemptOpenFollow(props.current, props.scope, s.id, a.id, props.openAttempts[a.id], props.following, attemptOpen(a, s.attempts, {}))
}
function toggleStep(s: ProgressStepView) {
  emit('manual')
  const now = stepOpen(s)
  ;(props.openSteps[props.scope] ??= {})[s.id] = !now
}
function toggleAttempt(s: ProgressStepView, a: StepAttemptView) {
  emit('manual')
  props.openAttempts[a.id] = !isAttemptOpen(s, a)
}
</script>

<template>
  <ul class="steps">
    <li v-for="s in steps" :key="s.id" :data-step="s.id">
      <div class="row spread clickable" @click="toggleStep(s)">
        <span>{{ stepOpen(s) ? '▾' : '▸' }} {{ s.id }}<span v-if="s.kind" class="small muted"> · {{ s.kind }}</span></span>
        <span class="badge" :class="stepStatusClass[s.status]">{{ stepStatusLabel[s.status] }}</span>
      </div>
      <div v-if="stepOpen(s)" class="attempts">
        <p v-if="stepEmptyText(s)" class="small muted">{{ stepEmptyText(s) }}</p>
        <div v-for="a in s.attempts" :key="a.id" class="attempt">
          <div class="small clickable" @click="toggleAttempt(s, a)">
            {{ isAttemptOpen(s, a) ? '▾' : '▸' }} Intento {{ a.number }} · {{ dateTime(a.started_at) }}<template v-if="!a.ended_at"> · en curso</template>
          </div>
          <template v-if="isAttemptOpen(s, a)">
            <CallBreakdown :calls="forAttempt(calls ?? [], a.id)" :commands="forAttempt(commands ?? [], a.id)" />
            <Transcript v-if="attemptBody(s).transcript" :key="a.id" :attempt="{ taskId: a.task_id, attemptId: a.id }" />
            <p v-else class="small muted">{{ attemptBody(s).text }}</p>
          </template>
        </div>
      </div>
    </li>
  </ul>
</template>

<style scoped>
.steps { list-style: none; margin: 0; padding: 0 0 0 4px; }
.steps li { padding: 4px 0; }
.attempts { margin: 6px 0 6px 18px; }
.attempt { margin-bottom: 8px; }
</style>
