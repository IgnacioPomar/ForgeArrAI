<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api'
import { useIdempotencyKey } from '../composables/idempotencyKey'
import { dateTime, integrationStatusLabel, shortSha } from '../format'
import { BAND_EFFORTS, FABLE } from '../policyEdit'
import { useSession } from '../stores/session'
import type { IdeaView, IntegrationComment, TaskView } from '../types'
import Transcript from './Transcript.vue'

// Integration of an idea into its target branch, as two explicit steps:
// prepare creates the candidate (merge --no-ff, checked, conflicts resolved
// if any) without touching the target; integrate publishes exactly that
// candidate. Everything is local: nothing is pushed or deployed.
const props = withDefaults(defineProps<{ idea: IdeaView; task: TaskView; transcript?: boolean }>(), { transcript: true })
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
// A publication that could not be done leaves the operation ready, with the reason it was held.
const publishBlocked = computed(() => op.value?.status === 'ready' && !!op.value.reason)
const canCancel = computed(() => ['preparing', 'resolving', 'ready'].includes(op.value?.status ?? ''))
// A failed operation whose candidate exists can be integrated anyway: the person says why, and the checks stay failed in the report.
const canOverride = computed(() => op.value?.status === 'failed' && !!op.value.candidate && op.value.checkpoint === 'candidate_created')
const overrideReason = ref('')
const ackTests = ref(false)

// Tests (unit, system, mutation) that failed on the candidate: integrating it leaves the target broken.
const failingTests = computed(() =>
  (props.task.checks ?? [])
    .filter((c) => c.scope === 'integration' && c.status === 'failed' && c.commit === op.value?.candidate && ['unit', 'system', 'mutation'].includes(c.type))
    .map((c) => c.check_id),
)
// A failed or stale operation of an idea ready to integrate can be corrected with a new unit; one that is ready is cancelled first.
const syncing = computed(() => props.task.sync?.status === 'running')
const canCorrect = computed(() => ready.value && ['failed', 'stale'].includes(op.value?.status ?? '') && !syncing.value)
const correctionHint = computed(() => (ready.value && op.value?.status === 'ready' ? 'Cancela la integración antes de crear una task de corrección.' : ''))
const showCorrection = ref(false)
const corrTitle = ref('')
const corrSpec = ref('')
// The model and the effort of a correction are the person's choice; sonnet and medium by default, never Fable or an effort above high (the server refuses them).
const DEFAULT_CORRECTION_MODEL = 'claude-sonnet-5-5'
const DEFAULT_CORRECTION_EFFORT = 'medium'
const cfg = useSession().config
const correctionModels = computed(() => (cfg?.plan_models ?? [DEFAULT_CORRECTION_MODEL]).filter((m) => m !== FABLE))
const corrModel = ref(DEFAULT_CORRECTION_MODEL)
const corrEffort = ref(DEFAULT_CORRECTION_EFFORT)
function openCorrection() {
  const checks = failingTests.value.length ? failingTests.value.join(', ') : (op.value?.reason ?? 'la integración')
  corrTitle.value = failingTests.value.length ? 'Corregir: fallan las pruebas ' + checks + ' tras integrar ' + target.value : 'Corregir el fallo de la integración en ' + target.value
  const lines = [
    'La integración ' + (op.value?.operation_id ?? '') + ' de esta historia en ' + target.value + ' falló y hay que corregirla.',
    '',
    'La rama de la historia ya incluye ' + target.value + ' (se ha mezclado automáticamente antes de empezar), así que el fallo debería reproducirse en tu copia.',
    failingTests.value.length ? 'Pruebas que fallan en el candidato: ' + checks + '.' : '',
    op.value?.reason ? '\nMotivo registrado:\n' + op.value.reason : '',
    op.value?.diagnostics ? '\nSalida:\n' + op.value.diagnostics : '',
    '',
    'Arréglalo sin cambiar el alcance de la historia y deja las pruebas en verde.',
  ]
  corrSpec.value = lines.filter((l, i) => l !== '' || lines[i - 1] !== '').join('\n')
  corrModel.value = correctionModels.value.includes(DEFAULT_CORRECTION_MODEL) ? DEFAULT_CORRECTION_MODEL : (correctionModels.value[0] ?? '')
  corrEffort.value = DEFAULT_CORRECTION_EFFORT
  showCorrection.value = true
}
const createCorrection = () =>
  act(async () => {
    await api.createCorrection(props.idea.id, op.value!.operation_id, {
      title: corrTitle.value.trim(),
      spec: corrSpec.value.trim(),
      model: corrModel.value || undefined,
      effort: corrEffort.value || undefined,
    })
    showCorrection.value = false
  })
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
  if (!confirm(`¿Integrar la historia en ${target.value}? Avanzará la rama local ${target.value} hasta el candidato comprobado (sin push ni despliegue) y la historia se archivará.`)) return
  act(async () => {
    const current = await api.integration(props.idea.id, op.value!.operation_id)
    await api.publishIntegration(props.idea.id, current, await publishKey.ensure())
    await publishKey.refresh()
  })
}
const override = () => {
  if (!overrideReason.value.trim()) return
  if (failingTests.value.length && !ackTests.value) return
  if (!confirm(`¿Ignorar las comprobaciones fallidas e integrar en ${target.value}? Quedará registrado con tu motivo y las comprobaciones seguirán constando como fallidas.`)) return
  act(async () => {
    const current = await api.integration(props.idea.id, op.value!.operation_id)
    await api.overrideIntegration(props.idea.id, op.value!, current.revision, overrideReason.value.trim(), await overrideKey.ensure(), ackTests.value)
    await overrideKey.refresh()
    overrideReason.value = ''
    ackTests.value = false
  })
}
const cancel = () => {
  if (confirm('¿Cancelar la integración? Se borra el candidato; la rama de la historia y el destino no cambian.')) act(() => api.cancelIntegration(props.idea.id, op.value!.operation_id))
}
// Every attempt that committed a resolution can be accepted (the publication moves the candidate branch to it); the latest one is the default.
const acceptables = computed(() => (op.value?.resolution?.attempts ?? []).filter((a) => a.candidate && a.candidate_tree))
const chosenAttempt = ref<number | undefined>()
const acceptable = computed(() => acceptables.value.find((a) => a.n === chosenAttempt.value) ?? acceptables.value[acceptables.value.length - 1])
// Resolving by hand: the person merges the idea into the target in their own copy, pushes it and gives the sha and the branch.
const manualCommit = ref('')
const manualBranch = ref('')
const manualCommand = computed(() => `git switch --detach ${shortSha(op.value?.target_tip)} && git merge --no-ff ${shortSha(op.value?.idea_tip)}`)
const canAdopt = computed(() => !!manualCommit.value.trim() && !!manualBranch.value.trim())
const adopt = () =>
  act(async () => {
    await api.respondIntegration(props.idea.id, op.value!.operation_id, {
      decision: 'adopt_manual',
      note: note.value || undefined,
      commit: manualCommit.value.trim(),
      branch: manualBranch.value.trim(),
    })
    note.value = ''
    manualCommit.value = ''
    manualBranch.value = ''
  })

// What the person can do next, per state of the operation: every state has an action but the ones that end it.
const nextSteps = computed(() => {
  const o = op.value
  if (!o) return ready.value ? 'Pulsa «Preparar integración»: se crea el candidato sin tocar el destino.' : ''
  switch (o.status) {
    case 'preparing':
      return 'La plataforma está preparando el candidato; no hace falta hacer nada. Puedes cancelar.'
    case 'resolving':
      return pause.value
        ? 'La resolución espera una decisión tuya: reintentar, aceptar un intento o resolver los conflictos a mano (más abajo).'
        : 'El resolutor o la puerta de integración están trabajando; no hace falta hacer nada. Puedes cancelar.'
    case 'ready':
      return publishBlocked.value
        ? 'Resuelve lo indicado arriba y pulsa «Integrar» de nuevo.'
        : 'El candidato está comprobado: pulsa «Integrar» para publicarlo, o cancela.'
    case 'publishing':
      return 'Se está publicando el candidato; no hace falta hacer nada.'
    case 'failed': {
      const options = [
        canCorrect.value ? 'crea una task de corrección' : '',
        canOverride.value ? 'ignora las comprobaciones e integra el candidato con un motivo' : '',
        canPrepare.value ? 'prepara la integración de nuevo' : '',
      ].filter(Boolean)
      return options.length ? 'La integración falló: ' + options.join(', o ') + '.' : 'La integración falló; la historia no está lista para integrar, así que no hay acción disponible ahora.'
    }
    case 'stale':
      return canPrepare.value ? 'El destino o la historia se movieron: pulsa «Preparar de nuevo».' : 'El destino o la historia se movieron; la historia debe volver a estar lista para integrar antes de preparar de nuevo.'
    case 'cancelled':
      return canPrepare.value ? 'La integración se canceló: puedes prepararla de nuevo.' : 'La integración se canceló.'
    default:
      return ''
  }
})
const respond = (decision: 'retry' | 'approve' | 'accept_attempt') =>
  act(async () => {
    await api.respondIntegration(props.idea.id, op.value!.operation_id, {
      decision,
      note: note.value || undefined,
      attempt: decision === 'accept_attempt' ? acceptable.value?.n : undefined,
    })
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
      <dt>Destino · historia</dt><dd class="mono">{{ shortSha(op.target_tip) }} · {{ shortSha(op.idea_tip) }}</dd>
      <template v-if="op.candidate"><dt>Candidato</dt><dd class="mono">{{ op.candidate_ref }} · {{ shortSha(op.candidate) }}</dd></template>
      <template v-if="op.fast_forward"><dt>Destino</dt><dd>No se movió desde la base de la historia: se reutilizan las pruebas del árbol de la historia.</dd></template>
      <template v-if="op.result"><dt>Resultado</dt><dd class="mono">{{ shortSha(op.result) }}</dd></template>
    </dl>
    <div v-if="publishBlocked" class="alert bad stack publish-blocked">
      <strong>La última publicación no se pudo hacer</strong>
      <span>{{ op?.reason }}</span>
      <span class="small">El destino no se ha tocado y el candidato sigue listo: resuelve lo indicado y pulsa «Integrar» de nuevo.</span>
    </div>
    <div v-else-if="op?.reason" class="alert" :class="op.status === 'failed' || op.status === 'stale' ? 'bad' : 'warn'">{{ op.reason }}</div>
    <div v-if="nextSteps" class="alert stack how-to-continue"><strong>Cómo seguir</strong><span>{{ nextSteps }}</span></div>
    <div v-if="op?.diagnostics" class="small mono diag">{{ op.diagnostics }}</div>
    <div v-if="op?.override" class="alert warn small">
      Se integra aunque la operación falló<template v-if="op.override.checks?.length"> (comprobaciones: <span class="mono">{{ op.override.checks.join(', ') }}</span>)</template> por decisión de {{ op.override.by || 'una persona' }}: {{ op.override.reason }}
    </div>
    <div v-if="failingTests.length" class="alert bad stack">
      <strong>Las pruebas fallan en el candidato: <span class="mono">{{ failingTests.join(', ') }}</span>.</strong>
      <div class="small">Integrarlo dejaría {{ target }} con pruebas rotas. Lo recomendable es crear una task de corrección.</div>
    </div>
    <div v-if="task.sync" class="small">
      <div v-if="task.sync.status === 'running'" class="alert warn">Trayendo {{ task.sync.target }} a la rama de la historia para la task {{ task.sync.unit }}…</div>
      <div v-else-if="task.sync.status === 'conflicts'" class="alert bad">
        Traer {{ task.sync.target }} a la rama de la historia se detiene en conflictos y no se ha tocado nada:
        <span v-for="c in task.sync.conflicts ?? []" :key="c.path" class="mono">{{ c.path }} </span>
      </div>
      <div v-else-if="task.sync.status === 'failed'" class="alert bad">La sincronización con {{ task.sync.target }} no se pudo hacer: {{ task.sync.reason }}</div>
      <div v-else-if="task.sync.reopened" class="muted">Corrección {{ task.sync.unit }} creada: {{ task.sync.target }} se mezcló en la rama de la historia.</div>
    </div>
    <div v-if="canCorrect" class="stack">
      <div class="row"><button class="primary" :disabled="acting" @click="openCorrection">Crear task de corrección</button></div>
      <div v-if="showCorrection" class="card stack">
        <div class="small muted">Primero se mezcla {{ target }} en la rama de la historia (automático, sin IA); después se añade la task y se repite todo el ciclo hasta una nueva integración.</div>
        <input v-model="corrTitle" placeholder="Título de la task" />
        <textarea v-model="corrSpec" rows="10" placeholder="Qué hay que corregir"></textarea>
        <div class="row">
          <label class="field">Modelo<select v-model="corrModel"><option v-for="m in correctionModels" :key="m" :value="m" :disabled="!cfg?.implement_models_available.includes(m)">{{ m }}{{ cfg?.implement_models_available.includes(m) ? '' : ' (sin runner)' }}</option></select></label>
          <label class="field">Esfuerzo<select v-model="corrEffort"><option v-for="e in BAND_EFFORTS" :key="e" :value="e">{{ e }}</option></select></label>
        </div>
        <div class="small muted">La task se ejecuta con el presupuesto de la banda de la política para ese modelo y esfuerzo; si lo agota, se detiene hasta que alguien lo amplíe.</div>
        <div class="row">
          <button class="primary" :disabled="acting || !corrTitle.trim() || !corrSpec.trim() || !corrModel" @click="createCorrection">Crear y empezar</button>
          <button :disabled="acting" @click="showCorrection = false">Cancelar</button>
        </div>
      </div>
    </div>
    <div v-else-if="correctionHint" class="small muted">{{ correctionHint }}</div>
    <details v-if="canOverride" :open="!failingTests.length">
      <summary class="small">{{ failingTests.length ? 'Ignorar e integrar igualmente (no recomendado)' : 'Ignorar e integrar' }}</summary>
      <div class="alert warn stack">
        <div class="small">La operación falló, pero el candidato existe. Puedes integrarlo igualmente: el informe seguirá mostrando el fallo y tu motivo.</div>
        <input v-model="overrideReason" placeholder="Motivo para ignorar las comprobaciones (obligatorio)" />
        <label v-if="failingTests.length" class="small"><input v-model="ackTests" type="checkbox" /> Entiendo que {{ target }} quedará con pruebas fallidas</label>
        <div class="row"><button class="danger" :disabled="acting || !overrideReason.trim() || (failingTests.length > 0 && !ackTests)" @click="override">Ignorar e integrar en {{ target }}</button></div>
      </div>
    </details>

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
        Cambios fuera de los archivos en conflicto: <span v-for="p in op.resolution.outside_paths" :key="p" class="mono" style="display: block">{{ p }}</span>
      </div>
    </div>
    <div v-if="pause" class="alert warn stack" style="white-space: pre-wrap">
      <div>{{ pause.message }}</div>
      <ul v-if="pause.questions?.length" class="small"><li v-for="q in pause.questions" :key="q">{{ q }}</li></ul>
      <input v-model="note" placeholder="Nota o decisión para el resolutor (opcional)" />
      <div class="row">
        <button :disabled="acting" @click="respond('retry')">Reintentar la resolución</button>
        <button v-if="pause.reason === 'review_unavailable'" :disabled="acting" @click="respond('approve')">Aceptar sin revisión</button>
        <button v-else-if="pause.reason === 'review_findings'" class="primary" :disabled="acting" @click="respond('approve')">Aceptar la resolución pese a los hallazgos</button>
        <select v-if="acceptables.length > 1" v-model="chosenAttempt" aria-label="Intento que se acepta">
          <option v-for="a in acceptables" :key="a.n" :value="a.n">Intento {{ a.n }} · {{ shortSha(a.candidate) }}</option>
        </select>
        <button v-if="acceptable" :class="{ primary: pause.reason === 'record_failed' }" :disabled="acting" @click="respond('accept_attempt')">
          {{ pause.reason === 'record_failed' ? 'Registrar la resolución de nuevo' : 'Aceptar el intento ' + acceptable.n + ' (' + shortSha(acceptable.candidate) + ')' }}
        </button>
      </div>
      <div v-if="acceptable" class="small muted">
        Aceptar el intento lo toma como candidato: la plataforma lo comprueba con la puerta de integración completa y, si una comprobación falla, podrás integrarlo igualmente con un motivo.
      </div>
      <details class="manual">
        <summary class="small">Resolver manualmente</summary>
        <div class="stack">
          <div class="small">En tu copia, resuelve los conflictos y empuja el merge:</div>
          <pre class="small mono">{{ manualCommand }}
# resuelve, git add, git commit, git push origin &lt;rama&gt;</pre>
          <div class="small">
            Padres esperados, en este orden: <span class="mono">{{ op?.target_tip }}</span> (destino) y <span class="mono">{{ op?.idea_tip }}</span> (historia).
            Se rechaza un commit con otros padres, con marcadores de conflicto o que descarte la historia.
          </div>
          <input v-model="manualBranch" placeholder="Rama que empujaste" />
          <input v-model="manualCommit" placeholder="Sha del merge resuelto" class="mono" />
          <div class="row"><button class="primary" :disabled="acting || !canAdopt" @click="adopt">Adoptar la resolución manual</button></div>
          <div class="small muted">La plataforma solo la verifica y la pasa por la puerta de integración completa; queda registrada con tu nombre.</div>
        </div>
      </details>
    </div>
    <ul v-if="op?.warnings?.length" class="small"><li v-for="w in op.warnings" :key="w">{{ w }}</li></ul>

    <div class="row">
      <button v-if="canPrepare" class="primary" :disabled="acting" @click="prepare">{{ op?.status === 'stale' ? 'Preparar de nuevo' : 'Preparar integración' }} en {{ target }}</button>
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
    <details v-if="op && transcript" class="transcript" :open="inFlight || op.status === 'failed'">
      <summary class="small">Transcripción de la integración</summary>
      <Transcript :key="op.operation_id" :integration="{ ideaId: idea.id, operationId: op.operation_id }" />
    </details>
  </section>
</template>

<style scoped>
.diag { white-space: pre-wrap; max-height: 160px; overflow: auto; }
.publish-blocked { border-width: 2px; }
</style>
