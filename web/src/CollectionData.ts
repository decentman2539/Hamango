import {libraries, seriesCoverURL} from './library'

export const collectionPageSize = 24
export interface FolderRef { libraryId:string; series:string }
export interface FolderCollection { id:number; revision:number; name:string; series:FolderRef[]; tags?:string[] }
export type CollectionDraft = {
  name:string
  revision?:number
} & ({id?:number; series:FolderRef[]} | {id?:string; books:string[]})

export function collectionCount(count:number, editions?:number) {
  return editions && editions > count ? count + ' 种 · ' + editions + ' 本' : count + ' 本书'
}

export function folderLibrary(folder: FolderRef) {
  const library = libraries.value.find(item => item.id === folder.libraryId)
  return library?.name ?? '已移出的书库'
}

export function folderName(folder: FolderRef) {
  return folder.series + ' · ' + folderLibrary(folder)
}

export function folderCover(folder?: FolderRef) {
  return folder && seriesCoverURL(folder.libraryId, folder.series)
}
