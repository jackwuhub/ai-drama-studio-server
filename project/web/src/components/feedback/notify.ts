import { notification } from 'ant-design-vue'
import { watch } from 'vue'

notification.config({ placement: 'topRight', maxCount: 3 })

export function notify(type: 'success' | 'error', message: string) {
  if (!message) return
  notification[type]({
    message,
    class: `pro-notice pro-notice--${type}`,
    duration: type === 'error' ? 8 : 4.5,
  })
}

export function useWorkspaceNotifications(state: { alert: string; success: string }) {
  // Observe message resets even when an action produces the same text in the same tick.
  watch(() => state.alert, value => notify('error', value), { flush: 'sync' })
  watch(() => state.success, value => notify('success', value), { flush: 'sync' })
}
