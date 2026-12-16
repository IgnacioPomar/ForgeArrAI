import { createRouter, createWebHistory } from 'vue-router'
import WorkflowList from './views/WorkflowList.vue'
import StoryList from './views/StoryList.vue'
import StoryWrite from './views/StoryWrite.vue'
import StoryDetail from './views/StoryDetail.vue'
import StoryElaborate from './views/StoryElaborate.vue'
import SkillList from './views/SkillList.vue'
import RunDetail from './views/RunDetail.vue'
import RunList from './views/RunList.vue'
import SpaceArchivedStories from './views/SpaceArchivedStories.vue'
import SpaceDetail from './views/SpaceDetail.vue'
import SpaceList from './views/SpaceList.vue'
import SpaceNew from './views/SpaceNew.vue'
import ExecutionDetail from './views/ExecutionDetail.vue'
import UnassignedRunners from './views/UnassignedRunners.vue'

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', component: StoryList },
    { path: '/stories/new', component: StoryWrite },
    { path: '/stories/:id/edit', component: StoryWrite, props: true },
    { path: '/stories/:id', component: StoryDetail, props: true },
    { path: '/stories/:id/elaborate', component: StoryElaborate, props: true },
    { path: '/runs', component: RunList },
    { path: '/runs/:id', component: RunDetail, props: true },
    { path: '/spaces', component: SpaceList },
    { path: '/spaces/new', component: SpaceNew },
    { path: '/spaces/:id', component: SpaceDetail, props: true },
    { path: '/spaces/:id/archived', component: SpaceArchivedStories, props: true },
    { path: '/executions/:id', component: ExecutionDetail, props: true },
    { path: '/runners', component: UnassignedRunners },
    { path: '/skills', component: SkillList },
    { path: '/skills/:skillKey', component: () => import('./views/SkillEdit.vue'), props: true },
    { path: '/selection-policy', component: () => import('./views/SelectionPolicy.vue') },
    { path: '/workflows', component: WorkflowList },
    { path: '/workflows/:id', component: () => import('./views/WorkflowEdit.vue'), props: true },
  ],
})
