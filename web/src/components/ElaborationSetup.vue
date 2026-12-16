<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { api, workflowsApi } from '../api'
import { useIdempotencyKey } from '../composables/idempotencyKey'
import { launchableKey, skillLaunchBlock, skillOptions, type SkillOption } from '../elaborationSkill'
import { defaultSkillKey, defaultToolModel, launchElaboration, toolModelOptions, type LaunchState } from '../elaboration'
import { useSession } from '../stores/session'
import type { StoryChatView, StoryView } from '../types'
import SkillViewDialog from './SkillViewDialog.vue'

// Previous step of an elaboration: only skill and model are asked, both with a
// default. Starts the first turn with a fixed message.
const props = defineProps<{ story: StoryView; chat: StoryChatView | null }>()
const emit = defineEmits<{ launched: [chat: StoryChatView] }>()
const cfg = useSession().config!
const key = useIdempotencyKey()

const options = ref<SkillOption[]>([])
const skillKey = ref('')
const loading = ref(true)
const error = ref('')
const sending = ref(false)
const viewing = ref(false)
// Survives a failed send: a retry does not open another conversation.
const launch: LaunchState = { chat: props.chat }

const models = computed(() => toolModelOptions(cfg))
const model = ref(defaultToolModel(cfg, props.chat))
const anyRunner = computed(() => models.value.some((o) => o.available))
const skillBlock = computed(() => (loading.value ? '' : skillLaunchBlock(options.value, skillKey.value)))
const canLaunch = computed(() => !loading.value && !sending.value && !skillBlock.value && !!model.value)

onMounted(async () => {
  try {
    const own = props.chat?.prompt.key ?? ''
    const [templates, space] = await Promise.all([
      workflowsApi.prompts(),
      own ? Promise.resolve(null) : workflowsApi.spaceElaborationSkill(props.story.space_id),
    ])
    skillKey.value = defaultSkillKey(props.chat, space?.effective.key ?? '')
    options.value = skillOptions(templates, skillKey.value)
    skillKey.value = launchableKey(options.value, skillKey.value)
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    loading.value = false
  }
})

async function go() {
  const sel = models.value.find((o) => o.value === model.value)
  if (!sel || !canLaunch.value) return
  sending.value = true
  error.value = ''
  try {
    const idempotencyKey = await key.ensure()
    const id = props.story.id
    const chat = await launchElaboration(
      {
        startChat: (r) => api.startChat(id, r),
        setChatSkill: (r) => api.setChatSkill(id, r),
        postChatMessage: (k, r) => api.postChatMessage(id, k, r),
      },
      launch,
      { skillKey: skillKey.value, tool: sel.tool, model: sel.model, idempotencyKey },
    )
    await key.refresh()
    emit('launched', chat)
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    sending.value = false
  }
}
</script>

<template>
  <section class="stack">
    <h2>Elaborar con IA</h2>
    <p v-if="loading" class="muted">Cargando…</p>
    <template v-else>
      <label>
        Skill
        <span class="row">
          <select v-model="skillKey" :disabled="sending">
            <option v-for="o in options" :key="o.key" :value="o.key" :disabled="o.disabled">{{ o.label }}</option>
          </select>
          <button type="button" :disabled="!skillKey || !options.some((o) => o.key === skillKey)" @click="viewing = true">Ver</button>
        </span>
      </label>
      <label>
        Modelo
        <select v-model="model" :disabled="sending || !anyRunner">
          <option v-for="o in models" :key="o.value" :value="o.value" :disabled="!o.available">{{ o.label }}</option>
        </select>
      </label>
      <p v-if="skillBlock" class="error">{{ skillBlock }}</p>
      <p v-if="!anyRunner" class="error">Ningún runner en línea puede ejecutar los modelos de elaboración. Conecta un runner e inténtalo de nuevo.</p>
      <p v-if="error" class="error">{{ error }}</p>
      <div class="row">
        <button type="button" class="primary" :disabled="!canLaunch" @click="go">{{ sending ? 'Lanzando…' : 'Elaborar con IA' }}</button>
        <router-link :to="`/stories/${story.id}`">Volver a la historia</router-link>
      </div>
    </template>
    <SkillViewDialog :skill-key="skillKey" :open="viewing" @close="viewing = false" />
  </section>
</template>
