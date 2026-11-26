<script setup lang="ts">
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { typeIcons, useSpaces } from '../stores/spaces'
import type { SpaceView } from '../types'

const props = defineProps<{ space: SpaceView; depth: number }>()
const emit = defineEmits<{ drop: [id: string, parent: SpaceView]; dropStory: [id: string, space: SpaceView] }>()
const spaces = useSpaces()
const router = useRouter()
const over = ref(false)

const kids = computed(() => spaces.children[props.space.id] ?? [])
const open = computed(() => !!spaces.expanded[props.space.id])

function onDragStart(e: DragEvent) {
  e.dataTransfer?.setData('application/x-forgearr-space', props.space.id)
  e.dataTransfer?.setData('text/plain', props.space.name)
  if (e.dataTransfer) e.dataTransfer.effectAllowed = 'move'
}

function onDrop(e: DragEvent) {
  over.value = false
  const storyId = e.dataTransfer?.getData('application/x-forgearr-story')
  if (storyId) return emit('dropStory', storyId, props.space)
  const id = e.dataTransfer?.getData('application/x-forgearr-space')
  if (id && id !== props.space.id) emit('drop', id, props.space)
}

function select() {
  spaces.setActive(props.space.id)
  router.push(`/spaces/${props.space.id}`)
}
</script>

<template>
  <li>
    <div
      class="node"
      :class="{ active: spaces.activeId === space.id, over, archived: space.status === 'archived' }"
      :style="{ paddingLeft: `${4 + depth * 14}px` }"
      draggable="true"
      @dragstart.stop="onDragStart"
      @dragover.prevent.stop="over = true"
      @dragleave="over = false"
      @drop.prevent.stop="onDrop"
    >
      <button class="twisty" :style="{ visibility: space.child_count ? 'visible' : 'hidden' }" :aria-label="open ? 'Plegar' : 'Desplegar'" @click.stop="spaces.toggle(space.id)">
        {{ open ? '▾' : '▸' }}
      </button>
      <a class="label" :title="`${spaces.typeLabel(space.type)} · ${space.name}`" @click.prevent="select">
        <span class="icon">{{ space.icon || typeIcons[space.type] || '📁' }}</span>
        <span class="name">{{ space.name }}</span>
        <span v-if="!space.has_primary_source" class="nosrc" title="Sin repositorio source principal">·</span>
      </a>
    </div>
    <ul v-if="open && kids.length">
      <SpaceNode v-for="c in kids" :key="c.id" :space="c" :depth="depth + 1" @drop="(id, parent) => emit('drop', id, parent)" @drop-story="(id, sp) => emit('dropStory', id, sp)" />
    </ul>
  </li>
</template>

<style scoped>
ul { list-style: none; margin: 0; padding: 0; }
.node { display: flex; align-items: center; gap: 2px; border-radius: 6px; padding: 1px 4px; }
.node:hover { background: var(--surface-2); }
.node.active { background: var(--accent-soft); }
.node.active .name { font-weight: 600; }
.node.over { outline: 2px dashed var(--accent); }
.node.archived { opacity: .55; }
.twisty { border: none; background: none; padding: 0 2px; width: 18px; color: var(--muted); font-size: 12px; }
.label { display: flex; align-items: center; gap: 6px; color: var(--text); cursor: pointer; min-width: 0; flex: 1; padding: 3px 0; }
.label:hover { text-decoration: none; }
.name { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.icon { width: 18px; text-align: center; flex: none; }
.nosrc { color: var(--warn); font-weight: 700; }
</style>
