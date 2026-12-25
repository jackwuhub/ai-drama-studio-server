;(() => {
  const section = document.querySelector('.creation-story')
  if (!section) return
  const stage = section.querySelector('.creation-stage')
  const header = document.querySelector('.home-header')
  const prompt = section.querySelector('.prompt-text')
  const steps = [...section.querySelectorAll('[data-phase]')]
  const label = section.querySelector('[data-phase-label]')
  const viewLabel = section.querySelector('[data-view-label]')
  const lensValue = section.querySelector('[data-lens-value]')
  const reduced = matchMedia('(prefers-reduced-motion: reduce)')
  const compact = matchMedia('(max-width: 850px), (max-width: 1100px) and (orientation: portrait)')
  const text = '雨夜街头，身穿深色风衣的女子回望，霓虹映在湿润路面，远处车灯闪烁，电影级光影，镜头缓缓向人物推进。'
  let driven = false, queued = false, lastText = ''
  const clamp = n => Math.max(0,Math.min(1,n))
  const smooth = (a,b,n) => {const t=clamp((n-a)/(b-a));return t*t*(3-2*t)}
  function write(value) {
    if (value !== lastText) { prompt.textContent=value; lastText=value }
  }
  function update() {
    queued = false
    if (!driven) { write(text); section.querySelector('.creation-content').inert=false; return }
    const rect = section.getBoundingClientRect()
    const mobileArrival = compact.matches && document.querySelector('.cinema-story')?.classList.contains('is-driven')
    const height = mobileArrival ? 0 : header.getBoundingClientRect().height
    const p = clamp((height-rect.top)/Math.max(1,rect.height-stage.offsetHeight))
    if (mobileArrival) {
      stage.style.visibility = rect.top > 1 ? 'hidden' : 'visible'
      section.style.setProperty('--arrival',String(smooth(0,.12,p)))
      section.style.setProperty('--arrival-image',String(1-smooth(.12,.24,p)))
      section.style.setProperty('--arrival-copy',String(smooth(.04,.14,p)))
    } else {
      stage.style.removeProperty('visibility')
    }
    const phase = p < .20 ? 0 : p < .49 ? 1 : p < .72 ? 2 : 3
    const color = smooth(.49,.72,p)
    const motion = smooth(.56,.70,p)
    const shift = smooth(.29,.53,p)
    const orb = smooth(.16,.30,p)*(1-smooth(.48,.62,p))
    const sketch = smooth(.28,.50,p)
    section.style.setProperty('--sketch-in','1')
    section.style.setProperty('--content-shift',String(shift))
    section.style.setProperty('--orb-opacity',String(orb))
    section.style.setProperty('--orb-size',String(.45+orb*.55))
    section.style.setProperty('--orb-x',String(62+shift*8)+'%')
    section.style.setProperty('--sketch-radius',String(sketch*150)+'%')
    section.style.setProperty('--color-radius',String(color*150)+'%')
    section.style.setProperty('--stream-progress',String(-smooth(.16,.42,p)*100))
    section.style.setProperty('--prompt-flash',String(smooth(.16,.28,p)*(1-smooth(.40,.54,p))))
    section.style.setProperty('--color-wipe',String((1-color)*100)+'%')
    section.style.setProperty('--film-motion',String(motion))
    section.style.setProperty('--rain-visible',String(smooth(.52,.72,p)))
    lensValue.textContent=Math.round(motion*100)+'%'
    section.style.setProperty('--scan-position',String(color*100)+'%')
    section.style.setProperty('--scan-visible',String(color > 0 && color < 1 ? 1 : 0))
    section.style.setProperty('--creation-progress',String(p))
    section.style.setProperty('--cut-copy',String(1-smooth(.86,.98,p)))
    section.style.setProperty('--handoff',String(smooth(.84,1,p)))
    section.querySelector('.creation-content').inert=p>=.99 || (mobileArrival && p<.10)
    write(text.slice(0,Math.ceil(text.length*clamp(p/.19))))
    label.textContent='0'+(phase+1)+' / 04'
    viewLabel.textContent=['PROMPT','STORYBOARD','IMAGE GENERATION','CAMERA MOVE'][phase]
    steps.forEach((step,i) => {
      step.classList.toggle('is-active',i===phase)
      if(i===phase) step.setAttribute('aria-current','step')
      else step.removeAttribute('aria-current')
    })
  }
  function schedule() {
    if (!queued) {queued=true;requestAnimationFrame(update)}
  }
  function configure() {
    driven = !reduced.matches && innerHeight >= 680
    section.classList.toggle('is-driven',driven)
    section.style.setProperty('--creation-header',header.getBoundingClientRect().height+'px')
    if (!driven) {
      stage.style.removeProperty('visibility')
      steps.forEach(step => {step.classList.remove('is-active');step.removeAttribute('aria-current')})
      label.textContent='01 / 04'
    }
    update()
  }
  addEventListener('scroll',schedule,{passive:true})
  addEventListener('resize',configure)
  reduced.addEventListener('change',configure)
  new ResizeObserver(configure).observe(header)
  configure()

})()

;(() => {
  const gallery=document.querySelector('.style-gallery')
  if (!gallery) return
  const header=document.querySelector('.home-header')
  const stage=gallery.querySelector('.gallery-pin')
  const controls=gallery.querySelector('.gallery-stage')
  const scene=gallery.querySelector('.gallery-scene')
  const monitor=gallery.querySelector('.gallery-monitor')
  const frame=gallery.querySelector('.gallery-full-frame')
  const buttons=[...gallery.querySelectorAll('[data-style]')]
  const images=[...gallery.querySelectorAll('[data-monitor-style]')]
  const plane=gallery.querySelector('.monitor-plane')
  // A projective transform maps a rectangle onto four screen corners.
  function projection([p0,p1,p2,p3],w,h) {
    const dx1=p1[0]-p2[0], dx2=p3[0]-p2[0], dx3=p0[0]-p1[0]+p2[0]-p3[0]
    const dy1=p1[1]-p2[1], dy2=p3[1]-p2[1], dy3=p0[1]-p1[1]+p2[1]-p3[1]
    const det=dx1*dy2-dx2*dy1
    const g=(dx3*dy2-dx2*dy3)/det, k=(dx1*dy3-dx3*dy1)/det
    const a=p1[0]-p0[0]+g*p1[0], b=p3[0]-p0[0]+k*p3[0]
    const d=p1[1]-p0[1]+g*p1[1], e=p3[1]-p0[1]+k*p3[1]
    return {
      css:'matrix3d('+[a/w,d/w,0,g/w,b/h,e/h,0,k/h,0,0,1,0,p0[0],p0[1],0,1].join(',')+')',
      point(x,y) {
        const u=x/w,v=y/h,z=g*u+k*v+1
        return [(a*u+b*v+p0[0])/z,(d*u+e*v+p0[1])/z]
      }
    }
  }
  const screen=projection([[324,125],[1405,74],[1405,605],[324,582]],1080,500)
  plane.style.transform=screen.css
  const previewCorners=[[0,0],[890,0],[890,500],[0,500]].map(([x,y])=>screen.point(x,y))
  const caption=gallery.querySelector('[data-style-kind]')
  const reduced=matchMedia('(prefers-reduced-motion: reduce)')
  const portrait=matchMedia('(max-width: 1100px) and (orientation: portrait)')
  const kinds=['三维动画质感 / 动物与奇幻森林','科幻概念设计 / 城市与建筑','真人电影质感 / 人物与场景','手绘水墨质感 / 山水与人物']
  const clamp=n=>Math.max(0,Math.min(1,n))
  const smooth=(a,b,n)=>{const t=clamp((n-a)/(b-a));return t*t*(3-2*t)}
  const fades=[[.12,.27],[.34,.49],[.56,.71],[.78,.93]]
  let driven=false,compact=false,queued=false,active=-2
  const currentFades=()=>compact ? [[.15,.29],...fades.slice(1)] : fades
  function select(index) {
    if (index===active) return
    active=index
    buttons.forEach((button,i)=>button.setAttribute('aria-pressed',String(i===index)))
    images.forEach((image,i)=>image.classList.toggle('is-active',i===index))
    caption.textContent=kinds[index] || '雨夜镜头'
    gallery.querySelector('[data-monitor-kind]').textContent=(kinds[index] || '真人电影质感').split(' / ')[0]
  }
  function update() {
    queued=false
    if (!driven) {select(active<0?0:active);return}
    const rect=gallery.getBoundingClientRect()
    const progress=clamp((header.offsetHeight-rect.top)/Math.max(1,rect.height-stage.offsetHeight))
    const pullback=smooth(0,compact ? .14 : .10,progress)
    if (compact) {
      gallery.style.setProperty('--compact-pullback',String(pullback))
      gallery.style.setProperty('--compact-controls',String(smooth(.7,1,pullback)))
      const offset=Math.max(12,(stage.offsetHeight-monitor.getBoundingClientRect().height-controls.offsetHeight-24)/2)
      gallery.style.setProperty('--compact-offset',offset+'px')
    }
    const box=scene.getBoundingClientRect()
    const cover=Math.max(box.width/1672,box.height/941)
    const position=compact && (innerWidth<=600 || portrait.matches) ? .82 : .62
    const left=(box.width-1672*cover)*position, top=(box.height-941*cover)*.5
    const initial=[[left,top],[left+1672*cover,top],[left+1672*cover,top+941*cover],[left,top+941*cover]]
    const scale=Math.max(box.width/1672,box.height/941)
    const ox=(box.width-1672*scale)/2, oy=(box.height-941*scale)/2
    let target
    if (compact) {
      const matrix=monitor.getScreenCTM()
      if (!matrix) return
      target=previewCorners.map(([x,y])=>{
        const point=new DOMPoint(x,y).matrixTransform(matrix)
        return [point.x-box.left,point.y-box.top]
      })
    } else {
      target=previewCorners.map(([x,y])=>[ox+x*scale,oy+y*scale])
    }
    const corners=initial.map(([x,y],i)=>[x+(target[i][0]-x)*pullback,y+(target[i][1]-y)*pullback])
    frame.style.transform=projection(corners,1672,941).css
    // Inherit the pin's visibility until the previous scene has handed off.
    frame.style.visibility=pullback>=1 ? 'hidden' : 'inherit'
    gallery.style.setProperty('--street-ready',pullback>=1 ? '1' : '0')
    // The full frame is the only moving image during the transition.
    stage.style.visibility=rect.top > header.offsetHeight + 1 ? 'hidden' : 'visible'
    gallery.style.setProperty('--gallery-controls',String(smooth(.10,.20,progress)))
    controls.inert=compact ? pullback<.75 : progress<.36
    // Reveal the next image across the screen with a soft edge.
    const styleFades=currentFades()
    images.forEach((image,i) => {
      const [start,end]=styleFades[i]
      const reveal=smooth(start,end,progress)
      image.style.opacity=reveal>0 ? '1' : '0'
      image.style.setProperty('--image-reveal',(-5+reveal*110)+'%')
      image.classList.toggle('is-revealing',reveal>0 && reveal<1)
    })
    let selected=-1
    styleFades.forEach(([start,end],i) => {
      if (progress >= (start+end)/2) selected=i
    })
    select(selected)
  }
  function schedule() {
    if (!queued) {queued=true;requestAnimationFrame(update)}
  }
  function configure() {
    compact=innerWidth<=850 || portrait.matches
    const creationDriven=document.querySelector('.creation-story')?.classList.contains('is-driven')
    driven=!reduced.matches && creationDriven && (compact ? innerHeight>=480 : innerHeight>=680)
    gallery.classList.toggle('is-compact',compact)
    monitor.setAttribute('viewBox',compact ? '270 45 1180 670' : '0 0 1672 941')
    gallery.classList.toggle('is-driven',driven)
    gallery.style.setProperty('--creation-header',header.offsetHeight+'px')
    if (!driven) {
      frame.style.visibility='hidden'
      gallery.style.setProperty('--street-ready','1')
      images.forEach(image=>{
        image.style.removeProperty('opacity')
        image.style.removeProperty('--image-reveal')
        image.classList.remove('is-revealing')
      })
      controls.inert=false
      stage.style.visibility=''
    }
    update()
  }
  buttons.forEach((button,index)=>button.addEventListener('click',()=>{
    if (!driven) {select(index);return}
    const top=gallery.getBoundingClientRect().top+scrollY-header.offsetHeight
    const travel=gallery.offsetHeight-stage.offsetHeight
    scrollTo({top:top+travel*(currentFades()[index][1]+.02),behavior:'smooth'})
  }))
  addEventListener('scroll',schedule,{passive:true})
  addEventListener('resize',configure)
  reduced.addEventListener('change',configure)
  new ResizeObserver(configure).observe(header)
  configure()
})()

;(() => {
  const reduced = matchMedia('(prefers-reduced-motion: reduce)')
  const atmospheres = document.querySelectorAll('.scene-atmosphere')
  if ('IntersectionObserver' in window) {
    const sceneObserver = new IntersectionObserver(entries => {
      entries.forEach(entry => entry.target.classList.toggle('is-in-view',entry.isIntersecting))
    })
    atmospheres.forEach(el => sceneObserver.observe(el))

  } else {
    atmospheres.forEach(el => el.classList.add('is-in-view'))
  }
})()

;(() => {
  const section=document.querySelector('.final-guide')
  if (!section || matchMedia('(prefers-reduced-motion: reduce)').matches) return
  const elements=[...section.querySelectorAll('.final-guide-intro [data-final-type]')]
  if (!('IntersectionObserver' in window)) return
  const values=elements.map(el => el.textContent.trim())
  let started=false, completed=false
  elements.forEach((el,i) => {
    const reserve=document.createElement('span')
    reserve.className='final-type-reserve';reserve.textContent=values[i]
    const output=document.createElement('span')
    output.className='final-type-output';output.setAttribute('aria-hidden','true')
    el.classList.add('final-type-wrap');el.replaceChildren(reserve,output)
  })
  section.classList.add('has-entrance')
  const observer=new IntersectionObserver(entries => {
    if (!entries.some(entry => entry.isIntersecting) || started) return
    started=true;observer.disconnect()
    const start=performance.now()
    const duration=values.reduce((sum,value) => sum+value.length,0)*42
    function frame(now) {
      if (completed) return
      let remaining=Math.floor((now-start)/42)
      elements.forEach((el,i) => {
        el.querySelector('.final-type-output').textContent=values[i].slice(0,Math.max(0,remaining))
        remaining-=values[i].length
      })
      if (now-start < duration) requestAnimationFrame(frame)
      else {completed=true;section.classList.add('is-revealed')}
    }
    requestAnimationFrame(frame)
  },{threshold:.15})
  observer.observe(section)
  section.addEventListener('focusin',() => {
    if (section.classList.contains('is-revealed')) return
    completed=true
    observer.disconnect()
    elements.forEach((el,i) => {el.querySelector('.final-type-output').textContent=values[i]})
    section.classList.add('is-revealed')
  })
})()
