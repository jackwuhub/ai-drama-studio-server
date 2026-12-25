async function loadReleases() {
  const list = document.querySelector('[data-releases]')
  const version = document.querySelector('[data-version]')
  if (!list && !version) return
  try {
    const response = await fetch('/api/v1/public/client-releases', { cache: 'no-cache' })
    if (!response.ok) throw new Error('unavailable')
    const data = await response.json()
    const items = Array.isArray(data.items) ? data.items : []
    if (version && items.length) version.textContent = 'Windows 桌面客户端 · 最新发布 ' + items[0].version
    if (!list) return
    list.replaceChildren()
    if (!items.length) { list.textContent = '暂无已发布的 Windows 版本，请稍后查看。'; return }
    for (const item of items) {
      const panel = document.createElement('article'); panel.className = 'panel release-row'
      const details = document.createElement('div')
      const title = document.createElement('h3'); title.textContent = 'Windows ' + item.architecture + ' · ' + item.version
      const info = document.createElement('p'); info.textContent = (item.size_bytes / 1048576).toFixed(1) + ' MiB'
      const notes = document.createElement('p'); notes.textContent = item.notes || '暂无更新说明'
      const hash = document.createElement('small'); hash.textContent = 'SHA-256 ' + item.sha256
      details.append(title, info, notes, hash)
      const link = document.createElement('a'); link.className = 'primary'; link.textContent = '下载此版本'
      link.href = '/api/v1/public/client-releases/' + encodeURIComponent(item.id) + '/download'
      panel.append(details, link); list.append(panel)
    }
  } catch {
    if (list) { list.textContent = '版本列表暂时无法加载，请稍后刷新。'; list.setAttribute('role','status') }
  }
}
loadReleases()
