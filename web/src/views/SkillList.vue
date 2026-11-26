<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { workflowsApi } from '../api'
import type { SkillTemplateView } from '../types'

const router = useRouter()
const list = ref<SkillTemplateView[] | null>(null)
const error = ref('')
const form = ref({ key: '', name: '', role: 'implementer' })

onMounted(async () => {
  try {
    list.value = await workflowsApi.prompts()
  } catch (e) {
    error.value = (e as Error).message
  }
})

async function create() {
  try {
    const f = form.value
    await workflowsApi.createSkill({ key: f.key.trim(), name: f.name.trim(), role: f.role.trim(), content: '' })
    await router.push(`/skills/${f.key.trim()}`)
  } catch (e) {
    error.value = (e as Error).message
  }
}
</script>

<template>
  <h1>Prompts</h1>
  <p class="muted">Plantillas versionadas que usan los pasos de agente de los workflows (<code>clave@versión</code>). Lo publicado no cambia.</p>
  <div v-if="error" class="alert bad">{{ error }}</div>
  <div class="card table-wrap" style="margin-bottom: 16px">
    <p v-if="!list" class="muted">Cargando…</p>
    <p v-else-if="!list.length" class="muted">No hay prompts.</p>
    <table v-else>
      <thead><tr><th>Clave</th><th>Nombre</th><th>Rol</th><th>Publicada</th></tr></thead>
      <tbody>
        <tr v-for="p in list" :key="p.key" class="clickable" @click="router.push(`/skills/${p.key}`)">
          <td><code>{{ p.key }}</code></td>
          <td><b>{{ p.name }}</b></td>
          <td>{{ p.role }}</td>
          <td>
            <span v-if="p.published_version">v{{ p.published_version }}</span><span v-else class="muted">—</span>
            <span v-if="p.has_draft" class="badge warn" style="margin-left: 6px">borrador</span>
          </td>
        </tr>
      </tbody>
    </table>
  </div>
  <form class="card row" @submit.prevent="create">
    <label class="field">Clave<input v-model="form.key" placeholder="style-fixer" /></label>
    <label class="field grow">Nombre<input v-model="form.name" /></label>
    <label class="field">Rol<input v-model="form.role" /></label>
    <button class="primary" :disabled="!form.key.trim() || !form.name.trim() || !form.role.trim()">Crear</button>
  </form>
</template>
