import { createApp } from 'vue'
import Antd from 'ant-design-vue'
import dayjs from 'dayjs'
import 'dayjs/locale/zh-cn'
import App from './App.vue'
import 'ant-design-vue/dist/reset.css'
import './styles/app.css'

const root = document.querySelector<HTMLElement>('#app')
const domain = root?.dataset.workspace
if (!root || (domain !== 'user' && domain !== 'admin')) throw new Error('Invalid workspace entry')
dayjs.locale('zh-cn')
const app = createApp(App, { domain }).use(Antd)
app.mount(root)
