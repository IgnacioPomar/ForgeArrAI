<script setup lang="ts">
import { computed } from 'vue'
import { integrationStatusLabel, shortSha } from '../format'
import type { StoryView, ExecutionView } from '../types'

// State of the integration of a story into its target branch: what was
// merged, the candidate, the result and what went wrong. It only reports; the
// actions (prepare, answer, override, publish, cancel, correct, comment) are in
// the call or the operation of the integration, in Llamadas.
const props = defineProps<{ story: StoryView; task: ExecutionView }>()

const op = computed(() => props.task.story_integration)
const target = computed(() => op.value?.target || props.task.base_ref || 'el destino')
// A publication that could not be done leaves the operation ready, with the reason it was held.
const publishBlocked = computed(() => op.value?.status === 'ready' && !!op.value.reason)
const visible = computed(() => props.task.lifecycle === 'story_branch_v1' && (props.story.status === 'READY_TO_INTEGRATE' || !!op.value || ['INTEGRATING', 'INTEGRATED'].includes(props.story.status)))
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
    <p v-if="!op" class="small muted">Todavía no hay operación: las acciones están en la pestaña Llamadas.</p>
    <dl v-if="op" class="kv small">
      <dt>Destino · historia</dt><dd class="mono">{{ shortSha(op.target_tip) }} · {{ shortSha(op.story_tip) }}</dd>
      <template v-if="op.candidate"><dt>Candidato</dt><dd class="mono">{{ op.candidate_ref }} · {{ shortSha(op.candidate) }}</dd></template>
      <template v-if="op.fast_forward"><dt>Destino</dt><dd>No se movió desde la base de la historia: se reutilizan las pruebas del árbol de la historia.</dd></template>
      <template v-if="op.result"><dt>Resultado</dt><dd class="mono">{{ shortSha(op.result) }}</dd></template>
    </dl>
    <div v-if="publishBlocked" class="alert bad stack publish-blocked">
      <strong>La última publicación no se pudo hacer</strong>
      <span>{{ op?.reason }}</span>
      <span class="small">El destino no se ha tocado y el candidato sigue listo: resuelve lo indicado y pulsa «Integrar» de nuevo, desde la llamada de integración.</span>
    </div>
    <div v-else-if="op?.reason" class="alert" :class="op.status === 'failed' || op.status === 'stale' ? 'bad' : 'warn'">{{ op.reason }}</div>
    <div v-if="op?.diagnostics" class="small mono diag">{{ op.diagnostics }}</div>
    <div v-if="op?.override" class="alert warn small">
      Se integra aunque la operación falló<template v-if="op.override.checks?.length"> (comprobaciones: <span class="mono">{{ op.override.checks.join(', ') }}</span>)</template> por decisión de {{ op.override.by || 'una persona' }}: {{ op.override.reason }}
    </div>
    <div v-if="task.sync" class="small">
      <div v-if="task.sync.status === 'running'" class="alert warn">Trayendo {{ task.sync.target }} a la rama de la historia para la task {{ task.sync.task }}…</div>
      <div v-else-if="task.sync.status === 'conflicts'" class="alert bad">
        Traer {{ task.sync.target }} a la rama de la historia se detiene en conflictos y no se ha tocado nada:
        <span v-for="c in task.sync.conflicts ?? []" :key="c.path" class="mono">{{ c.path }} </span>
      </div>
      <div v-else-if="task.sync.status === 'failed'" class="alert bad">La sincronización con {{ task.sync.target }} no se pudo hacer: {{ task.sync.reason }}</div>
      <div v-else-if="task.sync.reopened" class="muted">Corrección {{ task.sync.task }} creada: {{ task.sync.target }} se mezcló en la rama de la historia.</div>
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
        Cambios fuera de los archivos en conflicto: <span v-for="p in op.resolution.outside_paths" :key="p" class="mono" style="display: block">{{ p }}</span>
      </div>
    </div>
    <ul v-if="op?.warnings?.length" class="small"><li v-for="w in op.warnings" :key="w">{{ w }}</li></ul>
  </section>
</template>

<style scoped>
.diag { white-space: pre-wrap; max-height: 160px; overflow: auto; }
.publish-blocked { border-width: 2px; }
</style>
