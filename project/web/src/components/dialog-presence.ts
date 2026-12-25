import { cloneVNode, defineComponent, Fragment, h, inject, isVNode, provide, ref, watch, type InjectionKey, type Ref, type VNode } from 'vue'
import { Modal, Drawer } from 'ant-design-vue'

type Host = { open: Readonly<Ref<boolean>>; finish: () => void }
const dialogHostKey: InjectionKey<Host> = Symbol('dialog-host')

// Keeps a conditionally mounted dialog component alive until its Ant leave motion ends.
export const DialogHost = defineComponent({
  name: 'DialogHost',
  props: { open: Boolean },
  setup(props, { slots }) {
    const open = ref(props.open)
    const present = ref(props.open)
    let content: VNode[] = []
    watch(() => props.open, value => {
      open.value = value
      if (value) present.value = true
    }, { flush: 'sync' })
    provide(dialogHostKey, { open, finish: () => { if (!open.value) present.value = false } })
    return () => {
      if (!present.value) return null
      if (open.value) content = slots.default?.() ?? []
      return h(Fragment, null, content)
    }
  },
})

// Ant components invoke their own slots later. Retain those results too, since
// their slot functions may otherwise read a cleared selection during leave.
function retainNodes(nodes: VNode[], isOpen: () => boolean): VNode[] {
  return nodes.map(node => {
    if (!isVNode(node)) return node
    const copy = cloneVNode(node)
    if (Array.isArray(node.children)) {
      copy.children = retainNodes(node.children as VNode[], isOpen)
    } else if (node.children && typeof node.children === 'object') {
      const children: Record<string, unknown> = { ...node.children }
      for (const [key, value] of Object.entries(children)) {
        if (typeof value !== 'function') continue
        const cache = new Map<unknown, VNode[]>()
        children[key] = (...args: unknown[]) => {
          const key = args[0]
          if (isOpen()) {
            const result = retainNodes(value(...args) ?? [], isOpen)
            cache.set(key, result)
            return result
          }
          return cache.get(key) ?? []
        }
      }
      copy.children = children as VNode['children']
    }
    return copy
  })
}

function retainedDialog(kind: 'modal' | 'drawer') {
  return defineComponent({
    name: kind === 'modal' ? 'RetainedModal' : 'RetainedDrawer',
    inheritAttrs: false,
    props: { open: Boolean },
    setup(props, { attrs, slots }) {
      const host = inject(dialogHostKey, null)
      let content: Record<string, VNode[]> = {}
      let appearance: Record<string, unknown> = {}
      const isOpen = () => props.open && (host?.open.value ?? true)
      const released = ref(false)
      watch(isOpen, open => { if (open) released.value = false }, { flush: 'sync' })
      const release = () => {
        if (!isOpen()) {
          content = {}
          appearance = {}
          released.value = true
          host?.finish()
        }
      }
      return () => {
        const open = props.open && (host?.open.value ?? true)
        const events: Record<string, unknown> = {}
        const visual: Record<string, unknown> = {}
        for (const [key, value] of Object.entries(attrs)) {
          if (/^on[A-Z]|^onUpdate:/.test(key)) events[key] = value
          else visual[key] = value
        }
        if (open) {
          appearance = visual
          content = Object.fromEntries(Object.entries(slots).map(([key, slot]) => [key, retainNodes(slot?.() ?? [], isOpen)]))
        } else if (!released.value && !Object.keys(appearance).length) {
          appearance = visual
        }
        const afterClose = events.onAfterClose as (() => void) | undefined
        const afterOpenChange = events.onAfterOpenChange as ((value: boolean) => void) | undefined
        return h(kind === 'modal' ? Modal : Drawer, {
          ...appearance, ...events, open, destroyOnClose: true,
          ...(kind === 'modal' ? { onAfterClose: () => { release(); afterClose?.() } }
            : { onAfterOpenChange: (value: boolean) => { if (!value) release(); afterOpenChange?.(value) } }),
        }, Object.fromEntries(Object.entries(content).map(([key, nodes]) => [key, () => nodes])))
      }
    },
  })
}

export const RetainedModal = retainedDialog('modal')
export const RetainedDrawer = retainedDialog('drawer')
