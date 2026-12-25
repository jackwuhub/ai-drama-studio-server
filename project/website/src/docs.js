(() => {
  const links = [...document.querySelectorAll('.doc-sidebar a')]
  const sections = links.map(link => document.querySelector(link.getAttribute('href')))
  function update() {
    let active = 0
    const offset = document.querySelector('.docs-page .header').getBoundingClientRect().height + 35
    sections.forEach((section, index) => { if (section && section.getBoundingClientRect().top <= offset) active = index })
    links.forEach((link, index) => {
      if (index === active) link.setAttribute('aria-current', 'location')
      else link.removeAttribute('aria-current')
    })
  }
  let queued = false
  addEventListener('scroll', () => {
    if (!queued) { queued = true; requestAnimationFrame(() => { queued = false; update() }) }
  }, { passive: true })
  document.querySelectorAll('[data-copy]').forEach(button => {
    button.addEventListener('click', async () => {
      const value = button.closest('.code-block').querySelector('code').textContent
      try {
        if (navigator.clipboard && window.isSecureContext) await navigator.clipboard.writeText(value)
        else {
          const field = document.createElement('textarea')
          field.value = value
          field.style.position = 'fixed'
          field.style.opacity = '0'
          document.body.append(field)
          field.select()
          const copied = document.execCommand('copy')
          field.remove()
          button.focus()
          if (!copied) throw new Error('copy failed')
        }
        button.textContent = '已复制'
      } catch { button.textContent = '复制失败' }
      setTimeout(() => { button.textContent = '复制' }, 1600)
    })
  })
  update()
})()
