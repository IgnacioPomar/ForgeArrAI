<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api'
import { chatAfterRead, chatOrNull, pollInterval } from '../elaboration'
import ElaborationLoop from '../components/ElaborationLoop.vue'
import ElaborationSetup from '../components/ElaborationSetup.vue'
import type { StoryChatView, StoryView } from '../types'

const props = defineProps<{ id: string }>()
const route = useRoute()
const router = useRouter()
const story = ref<StoryView | null>(null)
const chat = ref<StoryChatView | null>(null)
const error = ref('')
const loading = ref(true)
// Bumped when an action replaces the conversation: older reads are dropped.
let chatGen = 0
let timer = 0
let stopped = false

// The conversation is read first and the story after, so that the version a
// proposal cites is already in the story.
let reading = false
let again = false
async function load() {
  // Reads never overlap: a request made during one repeats it afterwards.
  if (reading) {
    again = true
    return
  }
  reading = true
  try {
    do {
      again = false
      try {
        const gen = chatGen
        const loadedChat = await chatOrNull(() => api.chat(props.id))
        const loadedStory = await api.story(props.id)
        if (stopped) return
        chat.value = chatAfterRead(chat.value, loadedChat, gen, chatGen)
        story.value = loadedStory
        error.value = ''
      } catch (e) {
        if (stopped) return
        error.value = (e as Error).message
      } finally {
        loading.value = false
      }
    } while (again && !stopped)
  } finally {
    reading = false
  }
  if (stopped) return
  window.clearTimeout(timer)
  timer = window.setTimeout(load, pollInterval(chat.value, !!story.value?.active_run))
}
onMounted(load)
onUnmounted(() => {
  stopped = true
  window.clearTimeout(timer)
})

function setChat(c: StoryChatView) {
  chatGen++
  chat.value = c
}

// The previous step is shown without a conversation or when asked for.
const showSetup = () => !chat.value || route.query.setup === '1'
// The loop takes over: the URL no longer asks for the previous step.
async function launched(c: StoryChatView) {
  setChat(c)
  await router.replace(`/stories/${props.id}/elaborate`)
  await load()
}
</script>

<template>
  <p v-if="error && !story" class="error">{{ error }}</p>
  <p v-else-if="loading" class="muted">Cargando…</p>
  <template v-else-if="story">
    <p v-if="error" class="error">{{ error }}</p>
    <ElaborationSetup v-if="showSetup()" :story="story" :chat="chat" @launched="launched" />
    <ElaborationLoop v-else-if="chat" :story="story" :chat="chat" @chat="setChat" @changed="load" />
  </template>
</template>
