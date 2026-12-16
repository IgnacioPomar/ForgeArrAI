<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api'
import { chatOrNull } from '../elaboration'
import ElaborationSetup from '../components/ElaborationSetup.vue'
import type { StoryChatView, StoryView } from '../types'

const props = defineProps<{ id: string }>()
const route = useRoute()
const router = useRouter()
const story = ref<StoryView | null>(null)
const chat = ref<StoryChatView | null>(null)
const error = ref('')
const loading = ref(true)

onMounted(async () => {
  try {
    ;[story.value, chat.value] = await Promise.all([api.story(props.id), chatOrNull(() => api.chat(props.id))])
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    loading.value = false
  }
})

// The previous step is shown without a conversation or when asked for.
const showSetup = () => !chat.value || route.query.setup === '1'
// Until the loop exists, the story is where the turn is followed.
const launched = () => router.push(`/stories/${props.id}`)
</script>

<template>
  <p v-if="error" class="error">{{ error }}</p>
  <p v-else-if="loading" class="muted">Cargando…</p>
  <template v-else-if="story">
    <ElaborationSetup v-if="showSetup()" :story="story" :chat="chat" @launched="launched" />
    <p v-else>
      <router-link :to="`/stories/${id}`">← Volver a la historia</router-link>
    </p>
  </template>
</template>
