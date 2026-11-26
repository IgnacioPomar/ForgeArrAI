<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { workflowsApi } from '../api'
import {
  emptySkillState, errorFor, errorToShow, failedState, loadedState, mayApply, reloadsAfter, sourceLabel, visibleState,
  type SkillState, type SaveOutcome,
} from '../elaborationSkill'

// Elaboration prompt of a notebook (inherited by its children). Empty means:
// inherit. Only elaborator templates with a published version can be chosen.
const props = defineProps<{ id: string }>()
const state = ref<SkillState>(emptySkillState(props.id))
// Never shows what a load of another notebook left behind.
const current = computed(() => visibleState(state.value, props.id))

// Each load takes a ticket; only the latest one may write, so a slow response
// never replaces a newer view or choice.
let latest = 0
async function load() {
  const id = props.id
  const ticket = ++latest
  try {
    const [view, templates] = await Promise.all([workflowsApi.spaceElaborationSkill(id), workflowsApi.prompts()])
    if (mayApply(ticket, latest, id, props.id)) state.value = loadedState(id, view, templates)
  } catch (e) {
    if (mayApply(ticket, latest, id, props.id)) state.value = failedState(id, (e as Error).message, state.value)
  }
}
onMounted(load)
// Only a change of notebook empties the state; a reload keeps the view on screen.
watch(() => props.id, () => {
  state.value = emptySkillState(props.id)
  load()
})

// Saves run one after another, in the order the user chose them. Only the last
// one reloads, once it settles, so the select ends on what the server keeps.
let queued = 0
let saves: Promise<void> = Promise.resolve()
const outcomes: SaveOutcome[] = []
function change() {
  const id = props.id
  const key = current.value.choice || null
  const ticket = ++queued
  saves = saves
    .then(async () => {
      try {
        await workflowsApi.setSpaceElaborationSkill(id, key)
      } catch (e) {
        outcomes.push({ id, error: (e as Error).message })
      }
    })
    .then(async () => {
      if (!reloadsAfter(ticket, queued)) return
      const msg = errorToShow(outcomes.splice(0), id)
      await load()
      state.value = errorFor(state.value, id, msg)
    })
}
</script>

<template>
  <div class="row small">
    <label class="row">
      <span class="muted">Prompt de elaboración de historias</span>
      <select v-model="current.choice" @change="change">
        <option value="">Heredar</option>
        <option v-for="o in current.options" :key="o.key" :value="o.key" :disabled="o.disabled">{{ o.label }}</option>
      </select>
    </label>
    <span v-if="current.view" class="muted">
      → <router-link :to="`/skills/${current.view.effective.key}`">{{ current.view.effective.key }}</router-link> v{{ current.view.effective.version }}
      (de
      <template v-if="current.view.effective.source === 'space' && current.view.effective.source_space_id">
        <router-link :to="`/spaces/${current.view.effective.source_space_id}`">el cuaderno de origen</router-link>
      </template>
      <template v-else>{{ sourceLabel[current.view.effective.source] ?? current.view.effective.source }}</template>)
    </span>
    <span v-if="current.error" class="alert bad">{{ current.error }}</span>
  </div>
</template>
