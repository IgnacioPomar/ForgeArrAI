import { createRouter, createWebHistory } from 'vue-router'
import FlowList from './views/FlowList.vue'
import IdeaList from './views/IdeaList.vue'
import IdeaNew from './views/IdeaNew.vue'
import IdeaDetail from './views/IdeaDetail.vue'
import PromptList from './views/PromptList.vue'
import RunDetail from './views/RunDetail.vue'
import RunList from './views/RunList.vue'
import SpaceArchivedIdeas from './views/SpaceArchivedIdeas.vue'
import SpaceDetail from './views/SpaceDetail.vue'
import SpaceList from './views/SpaceList.vue'
import SpaceNew from './views/SpaceNew.vue'
import TaskDetail from './views/TaskDetail.vue'
import UnassignedRunners from './views/UnassignedRunners.vue'

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', component: IdeaList },
    { path: '/ideas/new', component: IdeaNew },
    { path: '/ideas/:id', component: IdeaDetail, props: true },
    { path: '/runs', component: RunList },
    { path: '/runs/:id', component: RunDetail, props: true },
    { path: '/spaces', component: SpaceList },
    { path: '/spaces/new', component: SpaceNew },
    { path: '/spaces/:id', component: SpaceDetail, props: true },
    { path: '/spaces/:id/archived', component: SpaceArchivedIdeas, props: true },
    { path: '/tasks/:id', component: TaskDetail, props: true },
    { path: '/runners', component: UnassignedRunners },
    { path: '/prompts', component: PromptList },
    { path: '/prompts/:promptKey', component: () => import('./views/PromptEdit.vue'), props: true },
    { path: '/selection-policy', component: () => import('./views/SelectionPolicy.vue') },
    { path: '/flows', component: FlowList },
    { path: '/flows/:id', component: () => import('./views/FlowEdit.vue'), props: true },
  ],
})
