<script setup lang="ts">
import { reactive } from 'vue'
import { dateTime } from '../format'
import type { ProgressCurrent, ProgressStepView } from '../types'
import { attemptBody, attemptOpen, stepEmptyText, stepOpen as isStepOpen, stepStatusClass, stepStatusLabel } from '../tasksView'
import Transcript from './Transcript.vue'

// Steps of a task (scope = its id) or of the final stage (scope = ''), each
// with its foldable attempts.
const props = defineProps<{ steps: ProgressStepView[]; scope: string; current?: ProgressCurrent }>()

// Manual choices; what is not here follows the defaults.
const openSteps = reactive<Record<string, boolean>>({})
const openAttempts = reactive<Record<number, boolean>>({})

function stepOpen(s: ProgressStepView): boolean {
  return isStepOpen(s, props.scope, props.current, openSteps)
}
function toggle(m: Record<string | number, boolean>, k: string | number, now: boolean) {
  m[k] = !now
}
</script>

<template>
  <ul class="steps">
    <li v-for="s in steps" :key="s.id" :data-step="s.id">
      <div class="row spread clickable" @click="toggle(openSteps, s.id, stepOpen(s))">
        <span>{{ stepOpen(s) ? '▾' : '▸' }} {{ s.id }}<span v-if="s.kind" class="small muted"> · {{ s.kind }}</span></span>
        <span class="badge" :class="stepStatusClass[s.status]">{{ stepStatusLabel[s.status] }}</span>
      </div>
      <div v-if="stepOpen(s)" class="attempts">
        <p v-if="stepEmptyText(s)" class="small muted">{{ stepEmptyText(s) }}</p>
        <div v-for="a in s.attempts" :key="a.id" class="attempt">
          <div class="small clickable" @click="toggle(openAttempts, a.id, attemptOpen(a, s.attempts, openAttempts))">
            {{ attemptOpen(a, s.attempts, openAttempts) ? '▾' : '▸' }} Intento {{ a.number }} · {{ dateTime(a.started_at) }}<template v-if="!a.ended_at"> · en curso</template>
          </div>
          <template v-if="attemptOpen(a, s.attempts, openAttempts)">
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
