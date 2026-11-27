<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { outsideClose } from '../outsideClose'
import { typeIcons, useSpaces } from '../stores/spaces'
import SpaceTree from './SpaceTree.vue'

const NONE = 'No hay cuaderno seleccionado'

const spaces = useSpaces()
const route = useRoute()
const root = ref<HTMLElement | null>(null)
const open = ref(false)
// The tree is mounted on the first opening and only hidden afterwards.
const mounted = ref(false)

// The breadcrumb (SpaceRef) carries no custom icon: the one of the type is shown.
const icon = computed(() => (spaces.active ? typeIcons[spaces.active.type] || '📁' : '📁'))
const label = computed(() => spaces.active?.name ?? NONE)
const pathTitle = computed(() => spaces.activePath.map((p) => p.name).join(' › ') || NONE)
// The tree paints the warnings, but it may be hidden or not mounted yet: the
// button signals them while there are any.
const warningTitle = computed(() => spaces.warnings.join('\n'))

function toggle() {
  open.value = !open.value
  if (open.value) mounted.value = true
}

function close() {
  open.value = false
}

const outside = outsideClose(document, close)

function onPointerDown(e: PointerEvent) {
  const target = e.target as Element
  outside.press(!!root.value?.contains(target), !!target.closest?.('[draggable="true"]'))
}

function onKeyDown(e: KeyboardEvent) {
  if (e.key === 'Escape') close()
}

// Choosing the notebook of the current page does not change the route.
function onPanelClick(e: MouseEvent) {
  if ((e.target as Element).closest('a')) close()
}

watch(() => route.fullPath, close)

onMounted(async () => {
  document.addEventListener('pointerdown', onPointerDown)
  document.addEventListener('keydown', onKeyDown)
  try {
    await spaces.loadMeta()
    await spaces.loadActivePath()
  } catch {
    // The button keeps the neutral text; the tree shows its own errors.
  }
})
onUnmounted(() => {
  document.removeEventListener('pointerdown', onPointerDown)
  outside.stopWaiting()
  document.removeEventListener('keydown', onKeyDown)
})
</script>

<template>
  <div ref="root" class="switcher">
    <button
      type="button"
      class="current"
      :class="{ muted: !spaces.active }"
      :title="pathTitle"
      aria-haspopup="true"
      :aria-expanded="open"
      @click="toggle"
    >
      <span>{{ icon }}</span>
      <span class="name">{{ label }}</span>
      <span v-if="spaces.warnings.length" class="warning" role="img" :title="warningTitle" :aria-label="`Avisos: ${warningTitle}`">⚠</span>
      <span aria-hidden="true">▾</span>
    </button>
    <div v-if="mounted" v-show="open" class="panel card" @click="onPanelClick">
      <SpaceTree />
    </div>
  </div>
</template>

<style scoped>
.switcher { position: relative; }
.current { max-width: 220px; padding: 3px 8px; }
.current.muted { color: var(--muted); }
.name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; min-width: 0; }
.warning { color: var(--warn); flex: none; }
.panel {
  position: absolute;
  right: 0;
  top: 100%;
  margin-top: 4px;
  width: 300px;
  max-width: calc(100vw - 32px);
  max-height: 70vh;
  overflow: auto;
  padding: 10px;
  z-index: 100;
  box-shadow: 0 8px 24px rgb(0 0 0 / .18);
}
/* On narrow windows the runner badge pushes the switcher away from the right
   edge: the panel hangs from the topbar instead, so it stays on screen. */
@media (max-width: 860px) {
  .switcher { position: static; }
  .panel { right: 16px; }
}
</style>
