<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import SpaceSwitcher from './components/SpaceSwitcher.vue'
import { useSession } from './stores/session'
import type { RunnerView } from './types'

const session = useSession()
const tokenInput = ref('')
let timer: number | undefined

const online = computed(() => session.runners.filter((r) => r.online))
const unassigned = computed(() => session.processes.filter((p) => !p.project).length)

const runnerTitle = (r: RunnerView) => {
  const agents = (r.agents ?? []).map((a) => `${a.cli} ${a.version || '?'} [${a.models?.length ? a.models.join(', ') : 'modelo por defecto'}]`)
  return `${r.id}: ${agents.join(' · ') || r.capabilities.join(', ')}`
}
const canPlan = computed(() => online.value.some((r) => r.capabilities.includes('plan:claude')))
const canReview = computed(() => online.value.some((r) => r.capabilities.includes('review:codex')))

onMounted(async () => {
  await session.load()
  await session.refreshRunners()
  timer = window.setInterval(() => session.refreshRunners(), 15000)
})
onUnmounted(() => window.clearInterval(timer))

function login() {
  session.login(tokenInput.value)
  tokenInput.value = ''
  session.refreshRunners()
}
</script>

<template>
  <header class="topbar">
    <div class="container row spread">
      <div class="row">
        <router-link to="/" class="brand">ForgeArrAI <span class="muted">· historias y planes</span></router-link>
        <router-link to="/spaces" class="small">Cuadernos</router-link>
        <router-link to="/runs" class="small">Ejecuciones</router-link>
        <router-link to="/runners" class="small">Runners</router-link>
        <router-link to="/workflows" class="small">Workflows</router-link>
        <router-link to="/selection-policy" class="small">Política</router-link>
        <router-link to="/skills" class="small">Skills</router-link>
      </div>
      <div class="row small actions">
        <SpaceSwitcher v-if="session.config && !session.needsLogin" />
        <span
          class="badge"
          :class="canPlan ? 'ok' : 'warn'"
          :title="online.map(runnerTitle).join('\n') || 'Ningún runner ha contactado en el último minuto'"
        >
          {{ online.length }} runner{{ online.length === 1 ? '' : 's' }}
          · plan {{ canPlan ? '✓' : '✗' }} · revisión {{ canReview ? '✓' : '✗' }}
          <template v-if="unassigned"> · {{ unassigned }} sin asignar</template>
        </span>
        <button v-if="session.token" class="link small" @click="session.logout()">Salir</button>
      </div>
    </div>
  </header>

  <main class="container">
    <div v-if="session.error" class="alert bad">No se puede contactar con el servidor: {{ session.error }}</div>
    <form v-if="session.needsLogin" class="card login" @submit.prevent="login">
      <h2>Acceso</h2>
      <p class="muted">El servidor exige un token de API (<code>--api-token</code>).</p>
      <div class="row">
        <input v-model="tokenInput" type="password" placeholder="Token" class="grow" autocomplete="current-password" />
        <button class="primary" :disabled="!tokenInput">Entrar</button>
      </div>
    </form>
    <router-view v-else-if="session.config" />
  </main>
</template>

<style scoped>
.topbar { background: var(--surface); border-bottom: 1px solid var(--border); }
.topbar .container { position: relative; padding-top: 10px; padding-bottom: 10px; }
.brand { font-weight: 700; color: var(--text); font-size: 15px; }
.brand:hover { text-decoration: none; }
/* Stays on the right when the topbar wraps. */
.actions { margin-left: auto; justify-content: flex-end; }
.login { max-width: 460px; margin: 40px auto; }
</style>
