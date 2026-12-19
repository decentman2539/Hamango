import {observeLoads} from './diagnostics'
import {createApp} from 'vue'
import {createRouter,createWebHashHistory,type RouteLocationNormalized} from 'vue-router'
import Search from './Search.vue'
import App from './App.vue'
import Dashboard from './Dashboard.vue'
import {clearShelfScroll,deferShelfFocus,deferShelfScroll,deferSearchEntry} from './shelfScroll'
import Shelf from './Shelf.vue'
import SeriesBrowser from './SeriesBrowser.vue'
import Detail from './Detail.vue'
import './style.css'
const watchedCatalog = {keepMountedDuringLibraryRefresh:true, watchCatalogVersion:true}
const scopedShelf = {...watchedCatalog, shelfSearch:true}
let readingShelfPosition: {path: string; left: number; top: number; focus?: string; entry?: number} | undefined
const router=createRouter({history:createWebHashHistory(),routes:[
 {path:'/search',component:Search,meta:{...watchedCatalog, volumeShelf:true,returnLabel:'返回搜索'}},
 {path:'/manage/duplicates',component:()=>import('./Duplicates.vue'),meta:{...watchedCatalog,scrollList:true}},
 {path:'/account/password',name:'change-password',component:()=>import('./ChangePassword.vue'),meta:{keepMountedDuringLibraryRefresh:true}},
 {path:'/manage/readers/new',name:'add-reader',component:()=>import('./Users.vue'),meta:{keepMountedDuringLibraryRefresh:true}},
 {path:'/account/api-keys',component:()=>import('./ApiKeys.vue'),meta:{keepMountedDuringLibraryRefresh:true}},
 {path:'/browse-series',component:SeriesBrowser,meta:scopedShelf},
 {path:'/library/:library',component:SeriesBrowser,meta:{...scopedShelf, volumeShelf:true}},
 {path:'/library/:library/volumes',component:Shelf,meta:{...scopedShelf, volumeShelf:true}},
 {path:'/collections/:id?',component:()=>import('./Collections.vue'),meta:{...watchedCatalog,scrollList:true,volumeShelf:true,returnLabel:'返回系列合集'}},
 {path:'/favorites',component:()=>import('./PersonalShelf.vue'),props:{kind:'favorite'},meta:{...watchedCatalog,scrollList:true,volumeShelf:true,returnLabel:'返回我的收藏'}},
 {path:'/readlists',component:()=>import('./PersonalShelf.vue'),props:{kind:'later'},meta:{...watchedCatalog,scrollList:true,volumeShelf:true,returnLabel:'返回稍后阅读'}},
 {path:'/shared-lists',component:()=>import('./ReadLists.vue'),meta:{...watchedCatalog,scrollList:true}},
 {path:'/readlists/:id',component:()=>import('./ReadLists.vue'),meta:{...watchedCatalog,scrollList:true}},
 {path:'/',component:Dashboard,meta:{...watchedCatalog,volumeShelf:true,returnLabel:'返回主页'}},
 {path:'/history',component:Dashboard,props:{historyOnly:true},meta:{...watchedCatalog,volumeShelf:true,returnLabel:'返回历史记录'}},
 {path:'/manage/libraries',component:()=>import('./Libraries.vue'),meta:{keepMountedDuringLibraryRefresh:true}},
 {path:'/manage/dashboard',component:()=>import('./ServerDashboard.vue'),meta:{keepMountedDuringLibraryRefresh:true}},
 {path:'/tasks',component:()=>import('./Tasks.vue'),meta:{keepMountedDuringLibraryRefresh:true}},
 {path:'/library',component:Shelf,meta:{...scopedShelf, volumeShelf:true}},
 {path:'/library/:library/series/:series',component:Shelf,meta:{...scopedShelf, volumeShelf:true}},
 {path:'/series/:series',component:Shelf,meta:{...scopedShelf, volumeShelf:true}},
 {path:'/book/:id',component:Detail,meta:{...watchedCatalog,scrollList:true}},
 {path:'/book/:id/read',name:'reader',component:()=>import('./Reader.vue'),meta:watchedCatalog}
],scrollBehavior(to,from,saved){
 if (!saved && to.path === from.path && to.matched.some(record =>
  record.components?.default === Shelf || record.components?.default === SeriesBrowser)) {
  const listQuery = (query: typeof to.query) => {
   const {filters, tagSearch, ...list} = query
   return list
  }
  if (JSON.stringify(listQuery(to.query)) === JSON.stringify(listQuery(from.query))) return false
 }
 const restoresList = to.path === '/' || to.path === '/history' || to.path === '/search' || to.matched.some(record =>
  record.components?.default === Shelf || record.components?.default === SeriesBrowser || record.meta.scrollList)
 const readingPosition = shelfReturnPosition(to, from)
 const position = saved ?? readingPosition
 if(position && position.top > 0 && restoresList && !document.querySelector('.shelf-ready')){
  deferShelfScroll(to.fullPath,position)
  return false
 }
 return position || {top:0}
}})
function shelfReturnPosition(to: RouteLocationNormalized, from: RouteLocationNormalized) {
 const returnedFromBook = to.meta.volumeShelf && from.query.shelf === to.fullPath &&
  (from.name === 'reader' || from.matched.some(record => record.components?.default === Detail))
 return returnedFromBook && readingShelfPosition?.path === to.fullPath ? readingShelfPosition : undefined
}
router.beforeEach((to,from)=>{
 clearShelfScroll()
 const origin = shelfReturnPosition(to, from)
 deferShelfFocus(origin?.focus)
 deferSearchEntry(to.path === "/search" ? origin?.entry : undefined)
 if (from.meta.volumeShelf && to.query.shelf === from.fullPath &&
     to.matched.some(record => record.components?.default === Detail)) {
  readingShelfPosition = {path: from.fullPath, left: window.scrollX, top: window.scrollY, focus: history.state?.shelfFocus, entry: history.state?.position}
 }
})
observeLoads()
createApp(App).use(router).mount('#app')
