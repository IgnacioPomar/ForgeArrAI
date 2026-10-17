<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api'
import { useIdempotencyKey } from '../composables/idempotencyKey'
import { dateTime, integrationStatusLabel, shortSha } from '../format'
import type { IdeaView, IntegrationComment, TaskView } from '../types'
import Transcript from './Transcript.vue'

// Integration of an idea into its target branch, as two explicit steps:
// prepare creates the candidate (merge --no-ff, checked, conflicts resolved
// if any) without touching the target; integrate publishes exactly that
// candidate. Everything is local: nothing is pushed or deployed.
const props = defineProps<{ idea: IdeaView; task: TaskView }>()
const emit = defineEmits<{ changed: [] }>()
const prepareKey = useIdempotencyKey()
const publishKey = useIdempotencyKey()
const overrideKey = useIdempotencyKey()

const acting = ref(false)
const error = ref('')
const note = ref('')

const op = computed(() => props.task.idea_integration)
const target = computed(() => op.value?.target || props.task.base_ref || 'el destino')
const inFlight = computed(() => ['preparing', 'resolving', 'ready', 'publishing'].includes(op.value?.status ?? ''))
const ready = computed(() => props.idea.status === 'READY_TO_INTEGRATE')
const canPrepare = computed(() => ready.value && !inFlight.value)
const canPublish = computed(() => op.value?.status === 'ready' && !!op.value.candidate)
const canCancel = computed(() => ['preparing', 'resolving', 'ready'].includes(op.value?.status ?? ''))
// A failed operation whose candidate exists can be integrated anyway: the person says why, and the checks stay failed in the report.
const canOverride = computed(() => op.value?.status === 'failed' && !!op.value.candidate && op.value.checkpoint === 'candidate_created')
const overrideReason = ref('')
const pause = computed(() => (op.value?.status === 'resolving' ? op.value.resolution?.pause : undefined))
const visible = computed(() => props.task.lifecycle === 'idea_branch_v1' && (ready.value || !!op.value || ['INTEGRATING', 'INTEGRATED'].includes(props.idea.status)))

// What people said about the operation (any status); they are also copied into its merge report.
const comments = ref<IntegrationComment[]>([])
const commentText = ref('')
async function loadComments() {
  if (!op.value) {
    comments.value = []
    return
  }
  comments.value = await api.integrationComments(props.idea.id, op.value.operation_id).catch(() => [])
}
watch(() => [op.value?.operation_id, op.value?.status], loadComments, { immediate: true })
const addComment = () =>
  act(async () => {
    await api.addIntegrationComment(props.idea.id, op.value!.operation_id, commentText.value)
    commentText.value = ''
    await loadComments()
  })

async function act(fn: () => Promise<unknown>) {
  error.value = ''
  acting.value = true
  try {
    await fn()
    emit('changed')
  } catch (e) {
    error.value = (e as Error).message
  } finally {
    acting.value = false
  }
}

const prepare = () => act(async () => {
  await api.prepareIntegration(props.idea.id, await prepareKey.ensure())
  await prepareKey.refresh()
})

// The publication states the candidate and the revision this page saw: a
// candidate it did not see is never published.
const publish = () => {
  if (!confirm(`¿Integrar la idea en ${target.value}? Avanzará la rama local ${target.value} hasta el candidato comprobado (sin push ni despliegue) y la idea se archivará.`)) return
  act(async () => {
    const current = await api.integration(props.idea.id, op.value!.operation_id)
    await api.publishIntegration(props.idea.id, current, await publishKey.ensure())
    await publishKey.refresh()
  })
}
const override = () => {
  if (!overrideReason.value.trim()) return
  if (!confirm(`¿Ignorar las comprobaciones fallidas e integrar en ${target.value}? Quedará registrado con tu motivo y las comprobaciones seguirán constando como fallidas.`)) return
  act(async () => {
    const current = await api.integration(props.idea.id, op.value!.operation_id)
    await api.overrideIntegration(props.idea.id, op.value!, current.revision, overrideReason.value.trim(), await overrideKey.ensure())
    await overrideKey.refresh()
    overrideReason.value = ''
  })
}
const cancel = () => {
  if (confirm('¿Cancelar la integración? Se borra el candidato; la rama de la idea y el destino no cambian.')) act(() => api.cancelIntegration(props.idea.id, op.value!.operation_id))
}
const respond = (decision: 'retry' | 'approve') =>
  act(async () => {
    await api.respondIntegration(props.idea.id, op.value!.operation_id, { decision, note: note.value || undefined })
    note.value = ''
  })
</script>

<template>
  <section v-if="visible" class="card stack" style="margin-top: 12px">
    <div class="row spread">
      <h3>Integración en {{ target }}</h3>
      <span v-if="op" class="badge" :class="{ ok: op.status === 'integrated' || op.status === 'ready', bad: op.status === 'failed' || op.status === 'stale', accent: ['preparing', 'resolving', 'publishing'].includes(op.status) }">
        {{ integrationStatusLabel[op.status] ?? op.status }}
      </span>
    </div>
    <p class="small muted">
      Merge <code>--no-ff</code> de <span class="mono">{{ task.branch }}</span> en {{ target }}. Preparar crea una rama candidata
      comprobada sin tocar el destino; integrar publica exactamente esa candidata. Todo es local.
    </p>
    <dl v-if="op" class="kv small">
      <dt>Destino · idea</dt><dd class="mono">{{ shortSha(op.target_tip) }} · {{ shortSha(op.idea_tip) }}</dd>
      <template v-if="op.candidate"><dt>Candidato</dt><dd class="mono">{{ op.candidate_ref }} · {{ shortSha(op.candidate) }}</dd></template>
      <template v-if="op.fast_forward"><dt>Destino</dt><dd>No se movió desde la base de la idea: se reutilizan las pruebas del árbol de la idea.</dd></template>
      <template v-if="op.result"><dt>Resultado</dt><dd class="mono">{{ shortSha(op.result) }}</dd></template>
    </dl>
    <div v-if="op?.reason" class="alert" :class="op.status === 'failed' || op.status === 'stale' ? 'bad' : 'warn'">{{ op.reason }}</div>
    <div v-if="op?.status === 'stale'" class="alert warn">El destino o la idea se movieron: prepara la integración otra vez.</div>
    <div v-if="op?.diagnostics" class="small mono diag">{{ op.diagnostics }}</div>
    <div v-if="op?.override" class="alert warn small">
      Se integra aunque la operación falló<template v-if="op.override.checks?.length"> (comprobaciones: <span class="mono">{{ op.override.checks.join(', ') }}</span>)</template> por decisión de {{ op.override.by || 'una persona' }}: {{ op.override.reason }}
    </div>
    <div v-if="canOverride" class="alert warn stack">
      <div class="small">La operación falló, pero el candidato existe. Puedes integrarlo igualmente: el informe seguirá mostrando el fallo y tu motivo.</div>
      <input v-model="overrideReason" placeholder="Motivo para ignorar las comprobaciones (obligatorio)" />
      <div class="row"><button class="danger" :disabled="acting || !overrideReason.trim()" @click="override">Ignorar e integrar en {{ target }}</button></div>
    </div>

    <div v-if="op?.conflicts?.length">
      <strong class="small">Conflictos</strong>
      <ul class="small">
        <li v-for="c in op.conflicts" :key="c.path"><span class="mono">{{ c.path }}</span> · {{ c.kind }}</li>
      </ul>
    </div>
    <div v-if="op?.resolution" class="small">
      Resolutor: {{ op.resolution.model || op.resolution.role }} · intentos {{ op.resolution.attempts?.length ?? 0 }}/{{ op.resolution.max_attempts }}
      <template v-if="op.resolution.resolved"> · resuelto<template v-if="op.resolution.review_approved"> y revisado</template></template>
      <div v-if="op.resolution.summary" class="muted">Resumen del agente (no verificado): {{ op.resolution.summary }}</div>
      <div v-if="op.resolution.outside_paths?.length" class="alert warn">
        Cambios fuera de los archivos en conflicto: <span v-for="p in op.resolution.outside_paths" :key="p" class="mono">{{ p }} </span>
      </div>
    </div>
    <div v-if="pause" class="alert warn stack">
      <div>{{ pause.message }}</div>
      <ul v-if="pause.questions?.length" class="small"><li v-for="q in pause.questions" :key="q">{{ q }}</li></ul>
      <input v-model="note" placeholder="Nota o decisión para el resolutor (opcional)" />
      <div class="row">
        <button :disabled="acting" @click="respond('retry')">Reintentar la resolución</button>
        <button v-if="pause.reason === 'review_unavailable'" :disabled="acting" @click="respond('approve')">Aceptar sin revisión</button>
      </div>
    </div>
    <ul v-if="op?.warnings?.length" class="small"><li v-for="w in op.warnings" :key="w">{{ w }}</li></ul>

    <div class="row">
      <button v-if="canPrepare" class="primary" :disabled="acting" @click="prepare">Preparar integración en {{ target }}</button>
      <button v-if="canPublish" class="primary" :disabled="acting" @click="publish">Integrar en {{ target }}</button>
      <button v-if="canCancel" class="danger" :disabled="acting" @click="cancel">Cancelar integración</button>
    </div>
    <div v-if="error" class="alert bad">{{ error }}</div>
    <div v-if="op" class="stack">
      <strong class="small">Comentarios</strong>
      <ul v-if="comments.length" class="small">
        <li v-for="m in comments" :key="m.id"><span class="muted">{{ m.author || 'una persona' }} · {{ dateTime(m.created_at) }}<template v-if="m.kind === 'override_reason'"> · motivo para ignorar las comprobaciones</template>:</span> {{ m.body }}</li>
      </ul>
      <div class="row">
        <input v-model="commentText" placeholder="Añade un comentario sobre esta integración" style="flex: 1" @keyup.enter="commentText.trim() && addComment()" />
        <button :disabled="acting || !commentText.trim()" @click="addComment">Comentar</button>
      </div>
    </div>
    <details v-if="op" class="transcript" :open="inFlight || op.status === 'failed'">
      <summary class="small">Transcripción de la integración</summary>
      <Transcript :key="op.operation_id" :integration="{ ideaId: idea.id, operationId: op.operation_id }" />
    </details>
  </section>
</template>

<style scoped>
.diag { white-space: pre-wrap; max-height: 160px; overflow: auto; }
</style>
