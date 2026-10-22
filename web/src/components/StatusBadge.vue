<script setup lang="ts">
import { computed } from 'vue'
import { storyStatusLabel, runStatusLabel } from '../format'

const props = defineProps<{ status: string; kind?: 'idea' | 'run' }>()
const tone: Record<string, string> = {
  PLAN_READY: 'ok', APPROVED: 'ok', succeeded: 'ok',
  AWAITING_ANSWERS: 'warn', ROUND_LIMIT: 'warn', PAUSED: 'warn', WAITING_HUMAN: 'warn', AWAITING_PLAN: 'warn', SUPERSEDED: 'warn', cancelled: 'warn', CANCELLED: 'warn',
  FAILED: 'bad', failed: 'bad', IMPLEMENTATION_FAILED: 'bad',
  DELIVERED: 'ok', READY_TO_INTEGRATE: 'ok', INTEGRATED: 'ok', TESTS_GREEN: 'ok',
  BLOCKED_CORRECTION_LIMIT: 'bad', BLOCKED_EXECUTION_ERROR: 'bad', BLOCKED_FAILURE: 'bad', BLOCKED_HUMAN_STEP: 'bad',
  IMPLEMENTING: 'accent', TESTING: 'accent', CORRECTING: 'accent', INTEGRATING: 'accent', PUBLISHING: 'accent',
  PLANNING: 'accent', running: 'accent', queued: 'accent',
}
const label = computed(() => (props.kind === 'run' ? runStatusLabel : storyStatusLabel)[props.status] ?? props.status)
</script>

<template>
  <span class="badge" :class="tone[status]">{{ label }}</span>
</template>
