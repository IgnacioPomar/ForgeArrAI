import { createRouter, createWebHistory } from 'vue-router'
import IdeaList from './views/IdeaList.vue'
import IdeaNew from './views/IdeaNew.vue'
import IdeaDetail from './views/IdeaDetail.vue'
import RunDetail from './views/RunDetail.vue'

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/', component: IdeaList },
    { path: '/ideas/new', component: IdeaNew },
    { path: '/ideas/:id', component: IdeaDetail, props: true },
    { path: '/runs/:id', component: RunDetail, props: true },
  ],
})
