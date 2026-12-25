;(() => {
  const story = document.querySelector('.cinema-story')
  if (!story) return
  const stage = story.querySelector('.cinema-stage')
  const intro = story.querySelector('.story-intro')
  const reveal = story.querySelector('.cinema-reveal')
  const header = document.querySelector('.home-header')
  const reduced = matchMedia('(prefers-reduced-motion: reduce)')
  const hint=story.querySelector('.scroll-hint')
  let queued = false, driven = false
  const clamp = n => Math.max(0, Math.min(1, n))
  const smooth = (a,b,n) => { const t=clamp((n-a)/(b-a)); return t*t*(3-2*t) }
  function update() {
    queued = false
    const root = document.documentElement
    const total = root.scrollHeight-innerHeight
    root.style.setProperty('--page-progress',total > 0 ? String(scrollY/total) : '0')
    const headerHeight = header.getBoundingClientRect().height
    story.style.setProperty('--story-header',headerHeight+'px')
    document.documentElement.style.setProperty('--public-header-height',headerHeight+'px')
    if (!driven) return
    const rect = story.getBoundingClientRect()
    const p = clamp((-rect.top)/Math.max(1,rect.height-stage.offsetHeight))
    const zoom = smooth(.17,.56,p)
    const lens = smooth(.24,.36,p)*(1-smooth(.52,.65,p))
    const open = smooth(.51,.79,p)
    const set = (key,value) => story.style.setProperty(key,String(value))
    set('--story-progress',p.toFixed(4))
    set('--set-scale',(1+zoom*5.1).toFixed(3))
    set('--set-opacity',(1-smooth(.53,.66,p)).toFixed(4))
    set('--shade-opacity',(1-smooth(.16,.34,p)).toFixed(4))
    set('--intro-opacity',(1-smooth(.16,.27,p)).toFixed(4))
    set('--lens-opacity',lens.toFixed(4))
    set('--lens-scale',(.55+zoom*1.35).toFixed(3))
    set('--studio-radius',(open*155).toFixed(2)+'%')
    set('--studio-opacity',smooth(.51,.58,p).toFixed(4))
    intro.inert = p > .27
    reveal.inert = p < .76
    set('--hint-opacity',1-smooth(.12,.25,p))
    hint.inert=p>.25
  }
  function schedule() {
    if (!queued) { queued=true; requestAnimationFrame(update) }
  }
  function configure() {
    driven = !reduced.matches && innerHeight >= 560
    story.classList.toggle('is-driven',driven)
    if (!driven) { intro.inert=false; reveal.inert=false; hint.inert=false }
    update()
  }
  story.querySelectorAll('[data-story-go]').forEach(button => {
    button.addEventListener('click',event => {
      if (!driven) {
        if (button.tagName === 'BUTTON') {
          const targets=[story,story.querySelector('.lens-caption'),reveal]
          targets[Number(button.dataset.storyGo)].scrollIntoView({behavior:'auto'})
        }
        return
      }
      event.preventDefault()
      const positions=[0,.43,.82]
      const top=story.getBoundingClientRect().top+scrollY
      const travel=story.offsetHeight-stage.offsetHeight
      scrollTo({top:top+travel*positions[Number(button.dataset.storyGo)],behavior:'smooth'})
    })
  })
  addEventListener('scroll',schedule,{passive:true})
  addEventListener('resize',configure)
  reduced.addEventListener('change',configure)
  new ResizeObserver(schedule).observe(header)
  configure()
})()
