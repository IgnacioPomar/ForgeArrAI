<script setup lang="ts">
import { computed } from 'vue'
import { renderMarkdown } from '../markdown'

const props = defineProps<{ source: string }>()
const html = computed(() => renderMarkdown(props.source))
</script>

<template>
  <!-- Sanitized with DOMPurify in renderMarkdown. -->
  <div class="markdown" v-html="html" />
</template>
