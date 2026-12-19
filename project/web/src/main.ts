import { createApp } from 'vue'
import Antd from 'ant-design-vue'
import dayjs from 'dayjs'
import 'dayjs/locale/zh-cn'
import App from './App.vue'
import 'ant-design-vue/dist/reset.css'
import './styles/app.css'

const domain = window.location.pathname.startsWith('/admin') ? 'admin' : 'user'
dayjs.locale('zh-cn')
const app = createApp(App, { domain }).use(Antd)
app.mount('#app')
