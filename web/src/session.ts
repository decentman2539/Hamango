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
