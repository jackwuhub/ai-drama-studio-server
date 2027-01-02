function architectureName(architecture) {
  return architecture === 'amd64' ? 'x64（AMD64）' : architecture === 'arm64' ? 'ARM64' : architecture
}

function architectureDescription(architecture) {
  return architecture === 'amd64' ? '适用于 Intel、AMD 的 64 位 Windows 电脑。'
    : architecture === 'arm64' ? '适用于 Snapdragon 等 ARM64 处理器的 Windows 电脑。' : ''
}

async function windowsArchitecture() {
  // Browser hints are optional. Never guess from a generic Win64 user agent.
  if (!navigator.userAgentData || navigator.userAgentData.platform !== 'Windows') return null
  try {
    const hints = await navigator.userAgentData.getHighEntropyValues(['architecture', 'bitness'])
    if (hints.bitness === '64' && hints.architecture === 'x86') return 'amd64'
    if (hints.bitness === '64' && hints.architecture === 'arm') return 'arm64'
  } catch { /* Manual selection remains available. */ }
  return null
}

function releaseDate(value) {
  if (!value) return null
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return null
  return new Intl.DateTimeFormat('zh-CN', {
    timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit'
  }).format(date)
}

async function loadReleases() {
  const list = document.querySelector('[data-releases]')
  const version = document.querySelector('[data-version]')
  if (!list && !version) return
  try {
    const response = await fetch('/api/v1/public/client-releases', { cache: 'no-cache' })
    if (!response.ok) throw new Error('unavailable')
    const data = await response.json()
    const published = Array.isArray(data.items) ? data.items : []
    if (version && published.length) version.textContent = 'Windows 桌面客户端 · 最新发布 ' + published[0].version
    const order = { amd64: 0, arm64: 1 }
    const items = published.slice().sort((a, b) => (order[a.architecture] ?? 2) - (order[b.architecture] ?? 2))
    if (!list) return
    list.replaceChildren()
    if (!items.length) {
      list.textContent = '暂无已上架的 Windows 版本，请稍后查看。'
      return
    }
    const detected = await windowsArchitecture()
    const recommended = detected && items.find(item => item.architecture === detected)
    const status = document.querySelector('[data-architecture-status]')
    if (status && recommended) {
      status.textContent = '已识别你的电脑为 ' + architectureName(detected) + '。'
      status.hidden = false
    }
    for (const item of items) {
      const panel = document.createElement('article')
      panel.className = 'panel download-card'
      const title = document.createElement('h3')
      title.textContent = 'Windows ' + architectureName(item.architecture)
      const heading = document.createElement('div')
      heading.className = 'download-card-heading'
      heading.append(title)
      panel.append(heading)
      if (recommended && recommended.id === item.id) {
        const badge = document.createElement('span')
        badge.className = 'download-badge'
        badge.textContent = '推荐下载'
        heading.append(badge)
      }
      if (item.architecture === 'arm64') {
        const label = document.createElement('span')
        label.className = 'architecture-badge'
        label.textContent = '仅 ARM 电脑'
        heading.append(label)
      }
      const info = document.createElement('p')
      info.className = 'release-meta'
      info.textContent = '版本 ' + item.version + ' · ' + (item.size_bytes / 1048576).toFixed(1) + ' MiB'
      const updated = document.createElement('p')
      updated.className = 'release-meta'
      const date = releaseDate(item.published_at)
      if (date) {
        const time = document.createElement('time')
        time.dateTime = item.published_at
        time.textContent = date
        updated.append('更新日期：', time)
      } else updated.textContent = '更新日期暂无记录'
      const compatibility = document.createElement('p')
      compatibility.className = 'release-meta'
      compatibility.textContent = architectureDescription(item.architecture)
      const notes = document.createElement('details')
      notes.className = 'release-notes'
      const notesSummary = document.createElement('summary')
      notesSummary.textContent = '更新说明'
      const notesText = document.createElement('p')
      notesText.textContent = item.notes || '暂无更新说明'
      notes.append(notesSummary, notesText)
      const checksum = document.createElement('details')
      const summary = document.createElement('summary')
      summary.textContent = '查看 SHA-256 校验值'
      const hash = document.createElement('code')
      hash.textContent = item.sha256
      checksum.append(summary, hash)
      const link = document.createElement('a')
      link.className = 'primary'
      link.textContent = '下载 ' + architectureName(item.architecture)
      link.href = item.download_url || '/api/v1/public/client-releases/' + encodeURIComponent(item.id) + '/download'
      const meta = document.createElement('div')
      meta.className = 'download-card-meta'
      meta.append(info, updated)
      const actions = document.createElement('div')
      actions.className = 'download-card-actions'
      actions.append(checksum, link)
      panel.append(compatibility, meta, notes, actions)
      list.append(panel)
    }
  } catch {
    if (list) list.textContent = '版本列表暂时无法加载，请稍后刷新。'
  }
}
loadReleases()
