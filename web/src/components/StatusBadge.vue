<script setup lang="ts">
import { computed } from 'vue'
import { ideaStatusLabel, runStatusLabel } from '../format'

const props = defineProps<{ status: string; kind?: 'idea' | 'run' }>()
const tone: Record<string, string> = {
  PLAN_READY: 'ok', APPROVED: 'ok', succeeded: 'ok',
  AWAITING_ANSWERS: 'warn', ROUND_LIMIT: 'warn', cancelled: 'warn', CANCELLED: 'warn',
  FAILED: 'bad', failed: 'bad',
  PLANNING: 'accent', running: 'accent', queued: 'accent',
}
const label = computed(() => (props.kind === 'run' ? runStatusLabel : ideaStatusLabel)[props.status] ?? props.status)
</script>

<template>
  <span class="badge" :class="tone[status]">{{ label }}</span>
</template>
