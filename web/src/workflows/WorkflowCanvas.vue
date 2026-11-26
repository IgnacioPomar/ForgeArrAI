<script setup lang="ts">
import '@vue-flow/core/dist/style.css'
import '@vue-flow/core/dist/theme-default.css'
import '@vue-flow/controls/dist/style.css'
import '@vue-flow/minimap/dist/style.css'
import { Controls } from '@vue-flow/controls'
import { MarkerType, VueFlow, type Connection, type EdgeMouseEvent, type NodeDragEvent, type NodeMouseEvent } from '@vue-flow/core'
import { MiniMap } from '@vue-flow/minimap'
import { computed } from 'vue'
import { ALL_STEP_KINDS, edgesOf, isStepNode, laneNodes, type EdgeKind, type GraphEdge, type GraphNode, type Point, type ToolDef } from './graph'
import LaneNode from './LaneNode.vue'
import StepNode from './StepNode.vue'
import type { StepNodeView } from './view'

// The graph of a flow on Vue Flow. The editor owns the steps; this only
// draws them (lanes, nodes, "after" and feedback edges) and reports what the
// user does: select, move, connect.
const props = defineProps<{
  nodes: GraphNode[]
  tools: Record<string, ToolDef>
  issues: Record<string, string[]>
  readonly: boolean
  selected: string | null
}>()
const emit = defineEmits<{
  select: [id: string | null]
  selectEdge: [edge: GraphEdge]
  connect: [kind: EdgeKind, source: string, target: string]
  move: [id: string, position: Point]
}>()


const vfNodes = computed(() => [
  ...laneNodes(props.nodes),
  ...props.nodes.filter(isStepNode).map((n) => ({
    id: n.id,
    type: n.type,
    position: { ...n.position },
    selected: n.id === props.selected,
    data: {
      stage: n.data.stage,
      step: n.data.step,
      tool: n.data.step.kind === 'tool' ? props.tools[n.data.step.tool ?? ''] : undefined,
      issues: props.issues[n.id] ?? [],
      readonly: props.readonly,
    } satisfies StepNodeView,
  })),
])

const vfEdges = computed(() =>
  edgesOf(props.nodes).map((e) =>
    e.data.kind === 'after'
      ? { ...e, type: 'smoothstep', markerEnd: MarkerType.ArrowClosed }
      : {
          ...e,
          type: 'default',
          markerEnd: MarkerType.ArrowClosed,
          style: { strokeDasharray: '6 4', stroke: 'var(--warn)' },
          labelBgStyle: { fill: 'var(--warn-soft)' },
          labelStyle: { fill: 'var(--warn)', fontSize: '11px', fontWeight: 600 },
        },
  ),
)

function onConnect(c: Connection) {
  if (props.readonly) return
  emit('connect', c.sourceHandle === 'feedback' ? 'feedback' : 'after', c.source, c.target)
}
function onDragStop(e: NodeDragEvent) {
  for (const n of e.nodes) if (n.type !== 'lane') emit('move', n.id, { x: n.position.x, y: n.position.y })
}
function onNodeClick(e: NodeMouseEvent) {
  if (e.node.type !== 'lane') emit('select', e.node.id)
}
function onEdgeClick(e: EdgeMouseEvent) {
  const found = edgesOf(props.nodes).find((x) => x.id === e.edge.id)
  if (found) emit('selectEdge', found)
}
const isValidConnection = (c: Connection) => c.source !== c.target && !c.source.startsWith('lane:') && !c.target.startsWith('lane:')
</script>

<template>
  <div class="canvas">
    <VueFlow
      :nodes="vfNodes"
      :edges="vfEdges"
      :nodes-draggable="!readonly"
      :nodes-connectable="!readonly"
      :edges-updatable="false"
      :delete-key-code="null"
      :is-valid-connection="isValidConnection"
      :min-zoom="0.3"
      :max-zoom="1.6"
      fit-view-on-init
      @connect="onConnect"
      @node-drag-stop="onDragStop"
      @node-click="onNodeClick"
      @edge-click="onEdgeClick"
      @pane-click="emit('select', null)"
    >
      <template v-for="k in ALL_STEP_KINDS" :key="k" #[`node-${k}`]="p">
        <StepNode :id="p.id" :data="p.data" :selected="p.selected" />
      </template>
      <template #node-lane="p">
        <LaneNode :data="p.data" />
      </template>
      <Controls :show-interactive="false" />
      <MiniMap pannable zoomable />
    </VueFlow>
  </div>
</template>

<style scoped>
.canvas { height: 560px; border: 1px solid var(--border); border-radius: var(--radius); background: var(--surface); }
.canvas :deep(.vue-flow__edge.selected .vue-flow__edge-path) { stroke-width: 3; }
.canvas :deep(.vue-flow__node-lane) { padding: 0; border: 0; background: transparent; pointer-events: none; }
</style>
