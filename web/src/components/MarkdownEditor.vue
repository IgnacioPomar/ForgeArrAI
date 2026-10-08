<script setup lang="ts">
import { ref } from 'vue'
import Markdown from './Markdown.vue'

const model = defineModel<string>({ required: true })
defineProps<{ rows?: number; placeholder?: string }>()
const preview = ref(false)
</script>

<template>
  <div class="editor">
    <div class="tabs">
      <button type="button" :class="{ active: !preview }" @click="preview = false">Escribir</button>
      <button type="button" :class="{ active: preview }" @click="preview = true">Vista previa</button>
    </div>
    <textarea v-if="!preview" v-model="model" :rows="rows ?? 16" :placeholder="placeholder" />
    <div v-else class="preview">
      <Markdown v-if="model.trim()" :source="model" />
      <p v-else class="muted">Nada que mostrar.</p>
    </div>
  </div>
</template>

<style scoped>
.editor .tabs { margin-bottom: 8px; }
.preview { min-height: 120px; padding: 4px 2px; }
</style>
