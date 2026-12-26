import {observeLoads} from './diagnostics'
import {createApp} from 'vue'
import {createRouter,createWebHashHistory,type RouteLocationNormalized} from 'vue-router'
import Search from './Search.vue'
import App from './App.vue'
import Dashboard from './Dashboard.vue'
import {captureShelfPosition,clearShelfScroll,deferShelfFocus,deferSearchEntry,scrollToShelf} from './shelfScroll'
import Shelf from './Shelf.vue'
import SeriesBrowser from './SeriesBrowser.vue'
import Detail from './Detail.vue'
import './style.css'
const watchedCatalog = {keepMountedDuringLibraryRefresh:true, watchCatalogVersion:true}
const scopedShelf = {...watchedCatalog, shelfSearch:true}
let shelfEntry: number | undefined
let readingShelfPosition: ReturnType<typeof captureShelfPosition> | undefined
let readingDetailEntry: number | undefined
const router=createRouter({history:createWebHashHistory(),routes:[
 {path:'/search',component:Search,meta:{guide:'search',...watchedCatalog, volumeShelf:true,returnLabel:'返回搜索'}},
 {path:'/account/password',name:'change-password',component:()=>import('./ChangePassword.vue'),meta:{guide:'password',keepMountedDuringLibraryRefresh:true}},
 {path:'/manage/readers/new',name:'add-reader',component:()=>import('./Users.vue'),meta:{guide:'users',keepMountedDuringLibraryRefresh:true}},
 {path:'/account/api-keys',component:()=>import('./ApiKeys.vue'),meta:{guide:'keys',keepMountedDuringLibraryRefresh:true}},
 {path:'/browse-series',component:SeriesBrowser,meta:{guide:'shelf',...scopedShelf}},
 {path:'/library/:library',component:SeriesBrowser,meta:{guide:'shelf',...scopedShelf, volumeShelf:true}},
 {path:'/library/:library/volumes',component:Shelf,meta:{guide:'volumes',...scopedShelf, volumeShelf:true}},
 {path:'/collections/:id?',component:()=>import('./Collections.vue'),meta:{guide:'collections',...watchedCatalog,scrollList:true,volumeShelf:true,returnLabel:'返回系列合集'}},
 {path:'/favorites',component:()=>import('./PersonalShelf.vue'),props:{kind:'favorite'},meta:{guide:'favorites',...watchedCatalog,scrollList:true,volumeShelf:true,returnLabel:'返回我的收藏'}},
 {path:'/readlists',component:()=>import('./PersonalShelf.vue'),props:{kind:'later'},meta:{guide:'later',...watchedCatalog,scrollList:true,volumeShelf:true,returnLabel:'返回稍后阅读'}},
 {path:'/shared-lists',component:()=>import('./ReadLists.vue'),meta:{guide:'lists',...watchedCatalog,scrollList:true}},
 {path:'/readlists/:id',component:()=>import('./ReadLists.vue'),meta:{guide:'list',...watchedCatalog,scrollList:true}},
 {path:'/',component:Dashboard,meta:{guide:'home',...watchedCatalog,volumeShelf:true,returnLabel:'返回主页'}},
 {path:'/history',component:Dashboard,props:{historyOnly:true},meta:{guide:'history',...watchedCatalog,volumeShelf:true,returnLabel:'返回历史记录'}},
 {path:'/manage/libraries',component:()=>import('./Libraries.vue'),meta:{guide:'libraries',keepMountedDuringLibraryRefresh:true}},
 {path:'/manage/dashboard',component:()=>import('./ServerDashboard.vue'),meta:{guide:'dashboard',keepMountedDuringLibraryRefresh:true}},
 {path:'/tasks',component:()=>import('./Tasks.vue'),meta:{guide:'tasks',keepMountedDuringLibraryRefresh:true}},
 {path:'/library',component:Shelf,meta:{guide:'volumes',...scopedShelf, volumeShelf:true}},
 {path:'/library/:library/series/:series',component:Shelf,meta:{guide:'series',...scopedShelf, volumeShelf:true}},
 {path:'/series/:series',component:Shelf,meta:{guide:'series',...scopedShelf, volumeShelf:true}},
 {path:'/book/:id',component:Detail,meta:{guide:'detail',...watchedCatalog,scrollList:true}},
 {path:'/book/:id/read',name:'reader',component:()=>import('./Reader.vue'),meta:{guide:'reader',...watchedCatalog}}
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
 // Re-opening the same book after Back reuses its history index and URL.
 // Router's pop cache may still refer to the discarded visit; a push to the
 // reader recorded the actual departure position on this history entry.
 const returningToDetail = saved && from.name === 'reader' && readingDetailEntry !== undefined &&
  history.state?.position === readingDetailEntry && isDetail(to)
 const origin = shelfReturnPosition(to, from)
 const position = (returningToDetail && history.state.scroll) || saved || origin
 const zoom = !saved || origin?.entry === history.state?.position ? origin?.zoom : undefined
 if(position && restoresList && (position.top > 0 || zoom)){
  scrollToShelf(to.fullPath, position, zoom)
  return false
 }
 if (position?.top || position?.left) return position
 // At pinch zoom, scrollTo(0, 0) can leave the visual viewport below the top.
 // Align both viewports before new content grows and anchors that offset.
 document.documentElement.scrollIntoView({block:'start', inline:'start'})
 return false
}})
function isDetail(route: RouteLocationNormalized) {
 return route.matched.some(record => record.components?.default === Detail)
}
function shelfReturnPosition(to: RouteLocationNormalized, from: RouteLocationNormalized) {
 const returnedFromBook = to.meta.volumeShelf && from.query.shelf === to.fullPath &&
  (from.name === 'reader' || isDetail(from))
 return returnedFromBook && readingShelfPosition?.path === to.fullPath ? readingShelfPosition : undefined
}
router.beforeEach((to,from)=>{
 clearShelfScroll()
 const origin = shelfReturnPosition(to, from)
 deferShelfFocus(origin?.focus)
 deferSearchEntry(to.path === "/search" ? origin?.entry : undefined)
 if (to.name === 'reader' && from.name !== 'reader') {
  // On Back/Forward the browser has already switched to the destination.
  readingDetailEntry = isDetail(from) && history.state?.current === from.fullPath ? history.state.position : undefined
 }
 if (from.meta.volumeShelf && to.query.shelf === from.fullPath && (isDetail(to) || to.name === 'reader')) {
  readingShelfPosition = captureShelfPosition(from.fullPath, shelfEntry)
 }
})
// On a pop the next beforeEach already sees the destination's history state.
router.afterEach((to, _from, failure) => {
 if (!failure && to.meta.volumeShelf) shelfEntry = history.state?.position
})
observeLoads()
function mount() { createApp(App).use(router).mount('#app') }
if ('showPopover' in HTMLElement.prototype) mount()
else void import('@oddbird/popover-polyfill').then(mount)
