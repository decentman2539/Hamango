import type {LibrarySource} from './library'
import {onMounted, onUnmounted, ref} from 'vue'

export interface User { id:number; email:string; avatar?:string; admin:boolean; download:boolean }
export const user=ref<User>()
export const appVersion=ref('')
export const claim=ref(false)
export async function refreshSession(){
 const response=await fetch('/api/session?catalog=1')
 if(!response.ok)throw Error('无法读取登录状态')
 const state: {user?:User; claim:boolean; guide?:string[]; libraries?:LibrarySource[]; appVersion?:string; version?:string; workVersion?:number}=await response.json()
 appVersion.value=state.appVersion ?? ''
 user.value=state.user
 claim.value=state.claim
 return state
}

export async function refreshDownloadPermission(signal: AbortSignal) {
 const owner = user.value
 if (!owner) return
 const response = await fetch('/api/session', {signal})
 if (!response.ok) return
 const {user: current} = await response.json()
 if (!signal.aborted && user.value === owner && current?.id === owner.id) {
  owner.download = current.download === true
 }
}

export function useDownloadPermission() {
 let request: AbortController | undefined
 function check() {
  request?.abort()
  request = new AbortController()
  void refreshDownloadPermission(request.signal).catch(() => {})
 }
 onMounted(() => {
  window.addEventListener('focus', check)
 })
 onUnmounted(() => {
  window.removeEventListener('focus', check)
  request?.abort()
 })
}

export async function accountError(response: Response) {
 const reason = response.status < 500 ? (await response.text()).trim() : ''
 return reason || '服务暂时不可用，请稍后重试'
}

export const connectionError = '无法连接服务，请检查网络后重试'
