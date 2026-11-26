<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api'
import StoryTable from './StoryTable.vue'
import type { StorySummary } from '../types'

// The two most recently archived stories of a notebook, with a link to all of
// them. Nothing is shown while the notebook has no archived stories.
const props = withDefaults(defineProps<{
  spaceId: string
  includeDescendants: boolean
  columns: 'compact' | 'full'
  spaceNames?: Record<string, string>
}>(), { spaceNames: () => ({}) })
const emit = defineEmits<{ changed: [] }>()

const stories = ref<StorySummary[]>([])
const total = ref<number | null>(null)
const error = ref('')

async function reload() {
  try {
    const page = await api.archivedStories(props.spaceId, props.includeDescendants, 2)
    stories.value = page.items
    total.value = page.total
    error.value = ''
  } catch (e) {
    error.value = (e as Error).message
  }
}
watch(() => [props.spaceId, props.includeDescendants], reload, { immediate: true })

async function unarchive(i: StorySummary) {
  try {
    await api.unarchiveStory(i.id)
    await reload()
    emit('changed')
  } catch (e) {
    error.value = (e as Error).message
  }
}

const allLink = computed(() => `/spaces/${props.spaceId}/archived${props.includeDescendants ? '?descendants=1' : ''}`)
defineExpose({ reload, total })
</script>

<template>
  <div v-if="error" class="alert bad" style="margin-bottom: 12px">{{ error }}</div>
  <section v-if="total" class="recent-archived">
    <div class="row spread" style="margin-bottom: 8px">
      <h3>Archivadas recientemente</h3>
      <router-link :to="allLink" class="small">Ver todas las archivadas ({{ total }}) →</router-link>
    </div>
    <StoryTable :stories="stories" :columns="columns" :space-names="spaceNames" date-field="archived_at" show-archive-toggle @toggle-archived="unarchive" />
  </section>
</template>

<style scoped>
.recent-archived { margin-bottom: 16px; }
h3 { margin: 0; }
</style>
