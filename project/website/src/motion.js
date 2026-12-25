(() => {
  const reduced = matchMedia('(prefers-reduced-motion: reduce)')
  const wide = matchMedia('(min-width: 901px) and (min-height: 720px)')
  const hero = document.querySelector('.cinematic-hero')
  if (!hero) return
  const chapterCanvas = document.querySelector('#chapter-art')
  const workflow = document.querySelector('.workflow')
  const chapters = [...document.querySelectorAll('[data-chapter]')]
  const entering = [...document.querySelectorAll('[data-scroll-in]')]
  const finale = document.querySelector('.home-finale')
  const finaleStage = finale?.querySelector('.finale-sticky')
  const names = ['STORYBOARD', 'CHARACTER LIBRARY', 'MODEL GENERATION']
  const root = document.documentElement
  let active = 0
  let chapterSize = { w: 0, h: 0 }

  function fit(el) {
    const rect = el.getBoundingClientRect()
    const dpr = Math.min(devicePixelRatio || 1, 2)
    const w = Math.max(1, rect.width), h = Math.max(1, rect.height)
    el.width = Math.round(w * dpr); el.height = Math.round(h * dpr)
    const ctx = el.getContext('2d')
    if (ctx) ctx.setTransform(dpr, 0, 0, dpr, 0, 0)
    return { w, h, ctx }
  }
  const TAU = Math.PI * 2
  function drawChapter() {
    const {w,h,ctx}=chapterSize
    if(!ctx || w<2 || h<2) return
    ctx.clearRect(0,0,w,h)
    const bg=ctx.createLinearGradient(0,0,w,h)
    bg.addColorStop(0,'#17172e'); bg.addColorStop(.55,'#101a32'); bg.addColorStop(1,'#211b3c')
    ctx.fillStyle=bg; ctx.fillRect(0,0,w,h)
    ctx.lineWidth=1; ctx.strokeStyle='#6773b222'
    for(let x=0;x<w;x+=28){ctx.beginPath();ctx.moveTo(x,0);ctx.lineTo(x,h);ctx.stroke()}
    for(let y=0;y<h;y+=28){ctx.beginPath();ctx.moveTo(0,y);ctx.lineTo(w,y);ctx.stroke()}
    const rect=(x,y,a,b,r,fill,stroke)=>{
      ctx.beginPath();ctx.roundRect(x,y,a,b,r);ctx.fillStyle=fill;ctx.fill()
      if(stroke){ctx.strokeStyle=stroke;ctx.stroke()}
    }
    if(active===0) {
      const fw=w*.59, fh=h*.64
      for(let i=2;i>=0;i--) {
        const x=w*.12+i*w*.095,y=h*.20-i*h*.048
        rect(x,y,fw,fh,9,['#19253e','#202546','#28264c'][i],'#7d7ab5')
        ctx.save();ctx.beginPath();ctx.roundRect(x+8,y+8,fw-16,fh-16,5);ctx.clip()
        const sky=ctx.createLinearGradient(x,y,x,y+fh)
        sky.addColorStop(0,'#494578');sky.addColorStop(.54,'#b181a5');sky.addColorStop(1,'#272944')
        ctx.fillStyle=sky;ctx.fillRect(x,y,fw,fh)
        ctx.fillStyle='#f4c3b4';ctx.beginPath();ctx.arc(x+fw*.69,y+fh*.31,fh*.105,0,TAU);ctx.fill()
        for(let k=0;k<4;k++){
          ctx.beginPath();ctx.moveTo(x,y+fh)
          for(let n=0;n<=32;n++){
            const px=x+n/32*fw, py=y+fh*(.53+k*.105)+Math.sin(n*.49+k*2)*fh*.07+Math.cos(n*.23+k)*fh*.055
            ctx.lineTo(px,py)
          }
          ctx.lineTo(x+fw,y+fh);ctx.closePath();ctx.fillStyle=['#68618d','#4d5079','#363d62','#242d4e'][k];ctx.fill()
        }
        ctx.restore()
      }
    } else if(active===1) {
      const x=w*.5,y=h*.48,r=Math.min(w,h)*.30
      for(let i=0;i<3;i++) {
        ctx.beginPath();ctx.ellipse(x,y,r*(1+i*.18),r*(.61+i*.13),-.35,0,TAU)
        ctx.strokeStyle=['#b5a5ff','#677bd2','#546294'][i];ctx.stroke()
      }
      ctx.save();ctx.translate(x,y)
      const g=ctx.createRadialGradient(-r*.25,-r*.55,0,0,0,r)
      g.addColorStop(0,'#c2b2ff');g.addColorStop(.5,'#7568c8');g.addColorStop(1,'#30345d')
      ctx.fillStyle=g;ctx.beginPath();ctx.ellipse(0,-r*.30,r*.28,r*.36,0,0,TAU);ctx.fill()
      ctx.beginPath();ctx.moveTo(-r*.62,r*.65);ctx.quadraticCurveTo(-r*.55,0,0,r*.06);ctx.quadraticCurveTo(r*.55,0,r*.62,r*.65);ctx.closePath();ctx.fill()
      ctx.restore()
      for(const [px,py] of [[.18,.25],[.82,.7],[.78,.2],[.22,.75]]) {
        rect(w*px-8,h*py-8,16,16,4,'#383465','#a191f5')
      }
    } else {
      const x=w*.5,y=h*.5,r=Math.min(w,h)*.30
      for(let j=0;j<8;j++) {
        const a=j/8*TAU
        ctx.beginPath();ctx.moveTo(x,y);ctx.lineTo(x+Math.cos(a)*r*1.55,y+Math.sin(a)*r*1.12)
        ctx.strokeStyle='#8478e477';ctx.stroke()
        rect(x+Math.cos(a)*r*1.55-6,y+Math.sin(a)*r*1.12-6,12,12,3,'#7163bc','#baadff')
      }
      for(let j=0;j<5;j++){
        ctx.beginPath();ctx.ellipse(x,y,r*(.35+j*.16),r*(.35+j*.16),0,0,TAU)
        ctx.strokeStyle=j%2?'#7567df':'#b29fff';ctx.stroke()
      }
      const g=ctx.createRadialGradient(x,y,0,x,y,r*.55);g.addColorStop(0,'#e6ddff');g.addColorStop(1,'#6852db00')
      ctx.fillStyle=g;ctx.fillRect(x-r,y-r,r*2,r*2)
    }
  }
  function select(index) {
    if(index===active) return
    active=index
    chapters.forEach((el,i)=>{
      el.classList.toggle('is-active',i===active)
      const button=el.querySelector('button')
      if(i===active) button.setAttribute('aria-current','step')
      else button.removeAttribute('aria-current')
    })
    document.querySelector('#visual-number').textContent='0'+(active+1)
    document.querySelector('#visual-title').textContent=names[active]
    workflow.style.setProperty('--chapter-progress',((active+1)/3*100)+'%')
    drawChapter()
    if(!reduced.matches && chapterCanvas.animate) {
      chapterCanvas.getAnimations().forEach(animation=>animation.cancel())
      chapterCanvas.animate(
        [{opacity:.35,transform:'scale(.985)'},{opacity:1,transform:'scale(1)'}],
        {duration:420,easing:'cubic-bezier(.2,.7,.2,1)'}
      )
    }
  }
  chapters[0].querySelector('button').setAttribute('aria-current','step')
  function scrollState() {
    const max=root.scrollHeight-innerHeight
    const headerHeight=document.querySelector('.home-header').offsetHeight
    root.style.setProperty('--header-height',headerHeight+'px')
    root.style.setProperty('--page-progress',(max>0?scrollY/max:0).toFixed(4))
    hero.style.setProperty('--hero-shift',reduced.matches||!wide.matches?'0px':Math.min(scrollY*.14,90)+'px')
    hero.style.setProperty('--hero-art-shift',Math.min(scrollY*.22,110)+'px')
    root.classList.toggle('scroll-motion-ready',!reduced.matches)
    const clamp = n => Math.max(0,Math.min(1,n))
    const ease = n => n*n*(3-2*n)
    function layoutTop(element) {
      let top=0
      for(let node=element;node;node=node.offsetParent) top+=node.offsetTop
      return top
    }
    for(const [index,element] of entering.entries()) {
      const top=layoutTop(element)-scrollY
      const stagger=element.closest('.capability-grid') ? Math.max(0,index-1)*.045 : 0
      const progress=reduced.matches ? 1 : ease(clamp((innerHeight*(1.06-stagger)-top)/(innerHeight*.64)))
      element.style.setProperty('--enter',progress.toFixed(4))
    }
    const workflowRect=workflow.getBoundingClientRect()
    workflow.style.setProperty('--workflow-progress',clamp((innerHeight-workflowRect.top)/(innerHeight+workflow.offsetHeight)).toFixed(4))
    if(finale && finaleStage) {
      const rect=finale.getBoundingClientRect()
      const sticky=getComputedStyle(finaleStage).position==='sticky' && !reduced.matches
      const travel=Math.max(1,finale.offsetHeight-finaleStage.offsetHeight)
      const progress=sticky
        ? clamp((innerHeight-rect.top)/(innerHeight+travel-headerHeight))
        : clamp((innerHeight-rect.top)/(innerHeight+rect.height))
      finale.style.setProperty('--final-progress',reduced.matches ? '.5' : ease(progress).toFixed(4))
    }
    if(wide.matches&&!reduced.matches) {
      const rect=workflow.getBoundingClientRect()
      const distance=workflow.offsetHeight-workflow.querySelector('.workflow-sticky').offsetHeight
      if(distance>0 && rect.top<=72 && rect.bottom>72) select(Math.max(0,Math.min(2,Math.round((72-rect.top)/distance*2))))
    }
  }
  let scrollQueued=false
  addEventListener('scroll',()=>{
    if(!scrollQueued){scrollQueued=true;requestAnimationFrame(()=>{scrollQueued=false;scrollState()})}
  },{passive:true})
  chapters.forEach((el,i)=>el.querySelector('button').addEventListener('click',()=>{
    select(i)
    if(wide.matches&&!reduced.matches) {
      const top=workflow.getBoundingClientRect().top+scrollY
      const distance=workflow.offsetHeight-workflow.querySelector('.workflow-sticky').offsetHeight
      scrollTo({top:top-72+distance*i/2,behavior:'smooth'})
    }
  }))
  function resize() {
    chapterSize=fit(chapterCanvas); drawChapter()
    workflow.classList.toggle('is-scroll-driven',wide.matches&&!reduced.matches)
    scrollState()
  }
  new ResizeObserver(resize).observe(hero)
  new ResizeObserver(()=>{chapterSize=fit(chapterCanvas);drawChapter()}).observe(chapterCanvas)
  if('IntersectionObserver' in window && !reduced.matches) {
    const moduleObserver=new IntersectionObserver(entries=>{
      for(const entry of entries) entry.target.classList.toggle('is-in-view',entry.isIntersecting)
    },{threshold:.2})
    document.querySelectorAll('.capability').forEach(element=>moduleObserver.observe(element))
    const observer=new IntersectionObserver(entries=>{
      for(const entry of entries) if(entry.isIntersecting) {entry.target.classList.add('revealed');observer.unobserve(entry.target)}
    },{threshold:.12})
    document.querySelectorAll('[data-reveal]').forEach(el=>observer.observe(el))
    root.classList.add('motion-ready')
  }
  reduced.addEventListener('change',resize);wide.addEventListener('change',resize)
  resize()
})()
