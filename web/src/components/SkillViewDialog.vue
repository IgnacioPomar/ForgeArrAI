<script setup lang="ts">
import { ref, watch } from 'vue'
import { workflowsApi } from '../api'

// Read-only view of the published content of a skill, in a native dialog.
const props = defineProps<{ skillKey: string; open: boolean }>()
const emit = defineEmits<{ close: [] }>()
const dlg = ref<HTMLDialogElement | null>(null)
const content = ref('')
const error = ref('')
const loading = ref(false)

async function load(key: string) {
  content.value = ''
  error.value = ''
  loading.value = true
  try {
    const d = await workflowsApi.prompt(key)
    if (key !== props.skillKey) return
    const v = d.versions.find((x) => x.version === d.published_version)
    content.value = v?.content ?? ''
  } catch (e) {
    if (key === props.skillKey) error.value = (e as Error).message
  } finally {
    if (key === props.skillKey) loading.value = false
  }
}

watch(
  () => [props.open, props.skillKey] as const,
  ([open, key]) => {
    if (open && key) {
      if (!dlg.value?.open) dlg.value?.showModal()
      load(key)
    } else if (dlg.value?.open) dlg.value.close()
  },
  { flush: 'post' },
)
</script>

<template>
  <dialog ref="dlg" class="skill-dialog" @close="emit('close')">
    <h3>{{ skillKey }}</h3>
    <p v-if="loading" class="muted">Cargando…</p>
    <p v-else-if="error" class="error">{{ error }}</p>
    <pre v-else class="skill-content">{{ content }}</pre>
    <button type="button" @click="emit('close')">Cerrar</button>
  </dialog>
</template>

<style scoped>
.skill-dialog { max-width: 50rem; width: 90vw; }
.skill-content { white-space: pre-wrap; max-height: 60vh; overflow: auto; }
</style>
