import {ref} from 'vue'

export interface User { id:number; email:string; admin:boolean; download:boolean }
export const user=ref<User>()
export const claim=ref(false)
export async function refreshSession(){
 const response=await fetch('/api/session')
 if(!response.ok)throw Error('无法读取登录状态')
 const state=await response.json()
 user.value=state.user
 claim.value=state.claim
}

export async function accountError(response: Response) {
 const reason = response.status < 500 ? (await response.text()).trim() : ''
 return reason || '服务暂时不可用，请稍后重试'
}

export const connectionError = '无法连接服务，请检查网络后重试'
