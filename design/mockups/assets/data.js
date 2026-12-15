// 渲染图的示意数据。名称、数量、时间都是编的。
const INSTANCE = '家里的 NAS'

const STORAGES = [
  { id: 'oss', name: '阿里云 OSS', type: 'S3 兼容', icon: 'cloud' },
  { id: 'jgy', name: '坚果云', type: 'WebDAV', icon: 'folder' },
  { id: 'r2', name: 'Cloudflare R2', type: 'S3 兼容', icon: 'cloud' },
]

const REPOS = [
  {
    id: 'oss-main',
    name: 'oss-main',
    path: 'oss-cn-hangzhou / nas-backup / restic',
    storage: '阿里云 OSS',
    icon: 'cloud',
    size: '312 GB',
    snapshots: 86,
    check: ['success', '3 天前校验通过'],
    plans: 3,
    kit: true,
  },
  {
    id: 'jianguoyun',
    name: 'jianguoyun',
    path: 'dav.jianguoyun.com / EasyBackup',
    storage: '坚果云',
    icon: 'folder',
    size: '41.6 GB',
    snapshots: 52,
    check: ['failed', '昨天校验失败：2 个数据包损坏'],
    plans: 2,
    kit: true,
  },
  {
    id: 'r2-offsite',
    name: 'r2-offsite',
    path: 'r2 / offsite',
    storage: 'Cloudflare R2',
    icon: 'cloud',
    size: '58.3 GB',
    snapshots: 14,
    check: ['queued', '还没有校验过'],
    plans: 1,
    kit: false,
  },
]

const PLANS = [
  {
    name: '照片',
    sources: '/sources/photos',
    files: '128,430 个文件 · 286 GB',
    targets: ['oss-main', 'r2-offsite'],
    schedule: '每天 02:00',
    next: '明天 02:00',
    last: ['running', '运行中 · 62%'],
    enabled: true,
  },
  {
    name: '文档',
    sources: '/sources/documents、/sources/work',
    files: '18,204 个文件 · 23.1 GB',
    targets: ['oss-main', 'jianguoyun'],
    schedule: '每小时',
    next: '今天 15:00',
    last: ['success', '成功 · 14:00'],
    enabled: true,
  },
  {
    name: '数据库导出',
    sources: '/sources/db-dumps',
    files: '42 个文件 · 3.4 GB',
    targets: ['oss-main'],
    schedule: '每天 03:30',
    next: '明天 03:30',
    last: ['warning', '部分成功 · 今天 03:30'],
    enabled: true,
  },
  {
    name: '手机相册',
    sources: '/sources/phone',
    files: '9,812 个文件 · 18.3 GB',
    targets: ['jianguoyun'],
    schedule: '每周日 04:00',
    next: '12 月 20 日 04:00',
    last: ['failed', '失败 · 12 月 13 日'],
    enabled: true,
  },
  {
    name: '旧电脑归档',
    sources: '/sources/archive',
    files: '2,150 个文件 · 54.8 GB',
    targets: ['r2-offsite'],
    schedule: '每月 1 日 05:00',
    next: '已停用',
    last: ['success', '成功 · 12 月 1 日'],
    enabled: false,
  },
]

const RUNS = [
  { st: 'running', what: '照片', to: 'oss-main', trigger: '定时', start: '14:02', dur: '18 分钟', sum: '已处理 177 GB / 286 GB' },
  { st: 'success', what: '文档', to: 'oss-main、jianguoyun', trigger: '定时', start: '14:00', dur: '1 分 12 秒', sum: '新增 36 个文件 · 82.4 MB' },
  { st: 'success', what: '文档', to: 'oss-main、jianguoyun', trigger: '定时', start: '13:00', dur: '58 秒', sum: '新增 4 个文件 · 1.2 MB' },
  { st: 'warning', what: '数据库导出', to: 'oss-main', trigger: '定时', start: '03:30', dur: '2 分 40 秒', sum: '2 个文件读取失败' },
  { st: 'success', what: '清理 oss-main', to: '', trigger: '定时', start: '03:00', dur: '6 分钟', sum: '回收 4.2 GB' },
  { st: 'failed', what: '校验 jianguoyun', to: '', trigger: '定时', start: '昨天 04:00', dur: '22 分钟', sum: '2 个数据包损坏' },
]
