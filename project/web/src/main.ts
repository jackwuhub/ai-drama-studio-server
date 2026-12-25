import { createApp } from 'vue'
import Antd from 'ant-design-vue'
import dayjs from 'dayjs'
import 'dayjs/locale/zh-cn'
import App from './App.vue'
import { DialogHost, RetainedModal, RetainedDrawer } from './components/dialog-presence'
import 'ant-design-vue/dist/reset.css'
import './styles/app.css'
import './styles/liquid-glass.css'
import './styles/modal-viewport.css'

const root = document.querySelector<HTMLElement>('#app')
const domain = root?.dataset.workspace
if (!root || (domain !== 'user' && domain !== 'admin')) throw new Error('Invalid workspace entry')
// Ant mounts dialogs, drawers and dropdowns outside #app.
document.documentElement.setAttribute('data-workspace-glass', '')
dayjs.locale('zh-cn')
const app = createApp(App, { domain }).use(Antd)
app.component('DialogHost', DialogHost).component('AModal', RetainedModal).component('ADrawer', RetainedDrawer)
app.mount(root)
