<script setup lang="ts">
import { computed } from 'vue'
import { money } from '../format'
import { budgetBars } from '../unitSelection'
import type { UnitBudgetView } from '../types'

const props = defineProps<{ budget?: UnitBudgetView }>()
const bars = computed(() => budgetBars(props.budget))
const fmt = (dim: string, v: number) => (dim === 'cost' ? money(v) : `${v.toFixed(1)} min`)
</script>

<template>
  <div v-if="budget" class="budget">
    <div v-for="b in bars" :key="b.dimension" class="bar-row">
      <div class="small">
        {{ b.label }}: {{ fmt(b.dimension, b.spent) }} de {{ fmt(b.dimension, b.limit) }}
        <span class="muted">({{ Math.round(b.fraction * 100) }} %)</span>
      </div>
      <div class="track" :title="b.label">
        <div class="fill" :class="b.level" :style="{ width: Math.min(b.fraction, 1) * 100 + '%' }" />
        <span v-for="m in b.marks" :key="m" class="mark" :style="{ left: Math.min(m, 1) * 100 + '%' }" :title="`${Math.round(m * 100)} %`" />
      </div>
    </div>
    <div v-if="!bars.length" class="small muted">Sin límite; coste gastado {{ money(budget.spent_usd) }} (estimación del proveedor).</div>
    <div class="small muted">
      Marcas al {{ (budget.thresholds?.length ? budget.thresholds : [0.5, 0.8, 1]).map((m) => Math.round(m * 100)).join(', ') }} %.
      <template v-if="budget.enforced">Se pausa al 100 %.</template>
      <template v-else>Solo se registra el consumo; no se corta.</template>
      <template v-if="budget.extra_usd || budget.extra_minutes"> Ampliado en {{ money(budget.extra_usd ?? 0) }} y {{ budget.extra_minutes ?? 0 }} min.</template>
    </div>
    <div v-if="budget.violations" class="small" style="color: var(--bad)">
      {{ budget.violations }} violación(es) detectada(s) después de la ejecución; la política no las impidió.
    </div>
  </div>
</template>

<style scoped>
.bar-row { margin-bottom: 6px; }
.track { position: relative; height: 8px; background: var(--border, #ddd); border-radius: 4px; overflow: visible; }
.fill { height: 100%; border-radius: 4px; background: var(--ok, #2a9d4a); }
.fill.warn { background: var(--warn, #d9a21b); }
.fill.bad { background: var(--bad, #c0392b); }
.mark { position: absolute; top: -2px; width: 1px; height: 12px; background: currentColor; opacity: 0.5; }
</style>
