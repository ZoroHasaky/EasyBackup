// 复制文字到剪贴板。经 http 访问局域网地址时浏览器不提供剪贴板接口，退回到 execCommand；都不行时返回 false。
export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text)
    return true
  } catch {
    const ta = document.createElement('textarea')
    ta.value = text
    ta.setAttribute('readonly', '')
    ta.style.position = 'fixed'
    ta.style.opacity = '0'
    document.body.appendChild(ta)
    ta.select()
    let ok = false
    try {
      ok = document.execCommand('copy')
    } catch {
      ok = false
    }
    ta.remove()
    return ok
  }
}

/**
 * 容器里的路径在 NAS 上对应哪里：/sources/<目录>/… 是 compose 里挂到 /sources/<目录> 的那个目录，
 * /restore/… 是挂到 /restore 的目录（RESTORE_DIR）。返回挂载点，不是这两类路径时返回空。
 */
export function mountOf(path: string): string {
  const m = /^\/(sources\/[^/]+|restore)(\/|$)/.exec(path)
  return m ? `/${m[1]}` : ''
}

/** 文件能在浏览器里怎样预览，按扩展名判断（与服务端 preview.go 的名单一致）。 */
export type PreviewKind = 'image' | 'video' | 'audio' | 'pdf' | 'text' | 'other'
const KINDS: Record<string, PreviewKind> = {
  jpg: 'image',
  jpeg: 'image',
  png: 'image',
  gif: 'image',
  webp: 'image',
  avif: 'image',
  bmp: 'image',
  heic: 'image',
  heif: 'image',
  pdf: 'pdf',
  mp4: 'video',
  m4v: 'video',
  webm: 'video',
  mov: 'video',
  mp3: 'audio',
  m4a: 'audio',
  aac: 'audio',
  flac: 'audio',
  wav: 'audio',
  ogg: 'audio',
  txt: 'text',
  log: 'text',
  md: 'text',
  csv: 'text',
  json: 'text',
}
export function previewKind(path: string): PreviewKind {
  const ext = /\.([^./]+)$/.exec(path)?.[1]?.toLowerCase() ?? ''
  return KINDS[ext] ?? 'other'
}
