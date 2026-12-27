import { mount } from 'svelte'
import './app.css'
import App from './App.svelte'
import { installZh } from './lib/i18n'

const app = mount(App, { target: document.getElementById('app')! })
// 中文文案层（lib/i18n）：翻译已渲染的页面，之后随页面变化继续翻译
installZh()

export default app
