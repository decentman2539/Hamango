import {createApp} from 'vue'
import {createRouter,createWebHashHistory} from 'vue-router'
import Search from './Search.vue'
import App from './App.vue'
import AccountForm from './AccountForm.vue'
import ChangePassword from './ChangePassword.vue'
import ApiKeys from './ApiKeys.vue'
import Collections from './Collections.vue'
import ReadLists from './ReadLists.vue'
import Dashboard from './Dashboard.vue'
import Tasks from './Tasks.vue'
import Libraries from './Libraries.vue'
import {clearShelfScroll,deferShelfScroll} from './shelfScroll'
import Shelf from './Shelf.vue'
import SeriesBrowser from './SeriesBrowser.vue'
import Detail from './Detail.vue'
import Reader from './Reader.vue'
import './style.css'
const router=createRouter({history:createWebHashHistory(),routes:[
 {path:'/search',component:Search,meta:{keepMountedDuringLibraryRefresh:true}},
 {path:'/account/password',name:'change-password',component:ChangePassword,meta:{keepMountedDuringLibraryRefresh:true}},
 {path:'/manage/readers/new',name:'add-reader',component:AccountForm,meta:{keepMountedDuringLibraryRefresh:true}},
 {path:'/account/api-keys',component:ApiKeys,meta:{keepMountedDuringLibraryRefresh:true}},
 {path:'/browse-series/:library?',component:SeriesBrowser},
 {path:'/collections/:id?',component:Collections},{path:'/readlists/:id?',component:ReadLists},{path:'/',component:Dashboard},{path:'/history',component:Dashboard,props:{historyOnly:true}},{path:'/manage/libraries',component:Libraries,meta:{keepMountedDuringLibraryRefresh:true}},{path:'/tasks',component:Tasks},{path:'/library/:library?',component:Shelf,meta:{keepMountedDuringLibraryRefresh:true}},{path:'/library/:library/series/:series',component:Shelf,meta:{keepMountedDuringLibraryRefresh:true}},{path:'/series/:series',component:Shelf,meta:{keepMountedDuringLibraryRefresh:true}},
 {path:'/book/:id',component:Detail,meta:{keepMountedDuringLibraryRefresh:true}},{path:'/book/:id/read',component:Reader,meta:{keepMountedDuringLibraryRefresh:true}}
],scrollBehavior(to,from,saved){
 if (!saved && to.path === from.path && to.matched.some(record => record.components?.default === Shelf)) {
  const listQuery = (query: typeof to.query) => {
   const {filters, tagSearch, ...list} = query
   return list
  }
  if (JSON.stringify(listQuery(to.query)) === JSON.stringify(listQuery(from.query))) return false
 }
 const restoresList = to.path === '/' || to.path === '/history' || to.path === '/search' || to.matched.some(record =>
  record.components?.default === Shelf || record.components?.default === SeriesBrowser || record.components?.default === ReadLists ||
  record.components?.default === Collections)
 if(saved && restoresList && !document.querySelector('.shelf-ready')){
  deferShelfScroll(to.fullPath,saved)
  return false
 }
 return saved || {top:0}
}})
router.beforeEach(()=>{clearShelfScroll()})
createApp(App).use(router).mount('#app')
