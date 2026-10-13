import { defineStore } from 'pinia'
import { ref } from 'vue'
import { api, getToken, runnersApi, setToken } from '../api'
import type { PlanningConfig, RunnerProcessView, RunnerView } from '../types'

export const useSession = defineStore('session', () => {
  const token = ref(getToken())
  const config = ref<PlanningConfig | null>(null)
  const runners = ref<RunnerView[]>([])
  // Online runner processes of the registry (assigned or not).
  const processes = ref<RunnerProcessView[]>([])
  const needsLogin = ref(false)
  const error = ref('')

  async function load() {
    try {
      config.value = await api.config()
      needsLogin.value = config.value.auth_required && !token.value
      error.value = ''
    } catch (e) {
      error.value = (e as Error).message
    }
  }

  async function refreshRunners() {
    if (needsLogin.value) return
    try {
      runners.value = await api.runners()
      processes.value = (await runnersApi.all().catch(() => ({ runners: [] }))).runners
      // Which models can run changes with the runners; patch in place so the
      // views holding config keep reacting.
      if (config.value) Object.assign(config.value, await api.config())
    } catch {
      // shown as "no runners"
    }
  }

  function login(value: string) {
    token.value = value.trim()
    setToken(token.value)
    needsLogin.value = false
  }

  function logout() {
    token.value = ''
    setToken('')
    needsLogin.value = !!config.value?.auth_required
  }

  function unauthorized() {
    token.value = ''
    setToken('')
    needsLogin.value = true
  }

  return { token, config, runners, processes, needsLogin, error, load, refreshRunners, login, logout, unauthorized }
})
