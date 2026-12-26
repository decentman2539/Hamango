export type Tip = [selector:string, title:string, text:string]

const search:Tip = ['.topbar-search','搜索书库','输入书名或作者，或从建议里选多个标签一起筛选。也可以粘贴漫画截图，查找对应卷册和页码。']
const browse:Tip = ['.shelf-tools','浏览书库','点封面查看详情，勾选左上角可批量收藏系列或卷册。只选卷册时，还能标记已读、稍后阅读或加入书单。']
const guides:Record<string,Tip[]> = {
  navigation:[
    ['[data-guide="reading"]','阅读区','主页可以接着上次读。选「全部书库」浏览所有漫画，或点下方的库名只看一个书库。'],
    ['[data-guide="personal"]','个人书架','在系列合集中找同一作品的各卷。在「我的书单」里自选漫画和阅读顺序。收藏、稍后阅读和历史记录帮你找回想看的书。'],
    ['[data-guide="server"]','服务器管理','在「管理书库」添加漫画目录，去「后台任务」看扫描结果。服务器看板能查看磁盘占用和管理图片缓存。'],
    ['.account-bar','我的账户','点头像更换照片、管理 API 密钥或重新开始引导。右边是退出登录。'],
  ],
  home:[
    search,
    ['.home-section h2, main .empty-state','主页书架','这里会列出最近加入和正在看的漫画。在「继续阅读」中点封面可续读，点书名可看详情。'],
  ],
  libraries:[
    ['.libs-toolbar-actions','管理书库','添加漫画目录后会自动扫描。在「定时扫描」为全部书库设置增量扫描计划，磁盘忙时可在「并发管理」调低并发。'],
    ['.lib-card-head','书库设置','点库名进入书架，点铅笔直接改名。开启「整理合集」才会自动匹配相关作品。'],
    ['.select-all-toggle','批量维护','点卡片空白处选中书库，或在这里全选，再扫描、分析或刷新元数据。单选时还可以导入漫画，或从「已移出」恢复漫画。'],
  ],
  shelf:[browse],
  volumes:[browse],
  series:[
    ['.shelf-tools','系列卷册','同一目录的漫画按卷排列。可以从系列进度继续，也可以单独选一卷。'],
  ],
  collections:[
    ['.collection-header .switcher','系列合集','「自动」按作品归组，「手动」由管理员挑选漫画，「目录」把多个系列放在一起。原文件不会移动。'],
    ['.collection-search','查找合集','按名称或标签查找当前类型的合集。自动合集需要管理员先在书库中开启「整理合集」。'],
  ],
  collection:[
    ['.collection-header','合集内容','这里按顺序列出收录的作品。同一卷有多个版本时，可以展开「全部版本」选择译本或扫描版。'],
  ],
  favorites:[['.personal-heading','我的收藏','点详情中的爱心就能收藏系列或单本漫画。在这里按类型或名称找回它们。']],
  later:[['.personal-heading','稍后阅读','点漫画详情里的书签暂存想看的漫画，再点一次就能移出。']],
  history:[
    ['main .empty-state, .history-grid .resume .info','历史记录','按最近阅读时间排列。点封面继续读，点书名查看详情。无痕阅读不会留下记录。'],
  ],
  search:[search],
  detail:[
    ['.book-actions','阅读与收藏','从上次的位置继续阅读，或者用无痕阅读临时翻看。爱心用于收藏，书签用于稍后阅读。'],
    ['.preview-header','内页预览','想从中间开始读？点下方的缩略图即可跳到对应页面。'],
  ],
  reader:[
    ['.reader-top','阅读工具','点画面中央可以显示或收起工具栏。翻页方向、双页布局和连续滚动都在阅读设置里。'],
    ['.reader-bottom','翻页与跳转','分页时点画面两侧翻页，连续模式上下滑动。拖进度条或点页码可以跳到指定位置。'],
  ],
  dashboard:[
    ['.distribution .storage','书库与缓存','环图只统计漫画原文件。点「图片缓存」展开明细，按书库预热封面、补齐内页或清理缓存。'],
    ['.resources .panel-heading','运行情况','这里显示最近五分钟的 CPU 和内存用量。下方的任务和接口记录可以帮助查找变慢的原因。'],
  ],
  tasks:[['.tasks-toolbar','后台任务','最近的扫描和维护任务排在前面。遇到异常时，打开任务查看影响范围和失败原因。']],
  users:[['.users-toolbar','用户管理','添加读者后，为每个人分配书库和下载权限。暂停账号会阻止登录，已有阅读记录会保留。']],
  lists:[['.index-heading','我的书单','按主题整理漫画，也能从漫画详情直接加入。新书单仅自己可见，在设置中可向本站读者公开。']],
  list:[['.list-title','书单内容','按排列顺序连续阅读。自己的书单还可以批量添加漫画、调整顺序和设置公开范围。']],
  keys:[
    ['.key-heading','设备与 API 密钥','建议每台设备单独创建一枚密钥。完整密钥只展示一次，请在创建后复制。'],
    ['.connection .key-heading','连接阅读器','复制所用客户端的连接地址，再按下方的说明填写密钥。停用设备后可以单独撤销它的密钥。'],
  ],
  password:[['form.account h2','修改密码','输入当前密码并确认新密码。保存后，所有设备都需要重新登录。']],
}

export function stepsFor(page:string):Tip[] { return guides[page] ?? [] }
