<script setup lang="ts">
import { ref } from 'vue'
import { api } from '../api'
import { dateTime } from '../format'
import type { ExecutionView } from '../types'

// Urgent skip of the checks of the publish_unit gate: the units published
// from now on skip them. It does not touch the checks of the unit cycle,
// finalize_idea or the integration, and the merge reports never show the
// skipped checks as green.
const props = defineProps<{ task: ExecutionView }>()
const emit = defineEmits<{ changed: [task: ExecutionView] }>()
const busy = ref(false)
const error = ref('')

async function toggle() {
  const on = !props.task.urgent_skip_publish_checks
  if (on && !confirm('¿Omitir las pruebas al publicar tasks? Quedará registrado con quién y cuándo, y los informes lo mostrarán como «pruebas omitidas por urgencia». No afecta al ciclo de la task, a la finalización ni a la integración.')) return
  busy.value = true
  error.value = ''
  try {
    emit('changed', await api.setUrgentSkip(props.task.id, on))
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div v-if="task.lifecycle === 'story_branch_v1'" class="row small">
    <label class="row" style="gap: 4px">
      <input type="checkbox" :checked="!!task.urgent_skip_publish_checks" :disabled="busy" @change="toggle" />
      Urgente: omitir pruebas al publicar tasks
    </label>
    <span v-if="task.urgent_skip_publish_checks" class="badge warn">
      activa<template v-if="task.urgent_skip_by"> · {{ task.urgent_skip_by }}</template><template v-if="task.urgent_skip_at"> · {{ dateTime(task.urgent_skip_at) }}</template>
    </span>
    <span v-if="error" class="err">{{ error }}</span>
  </div>
</template>
