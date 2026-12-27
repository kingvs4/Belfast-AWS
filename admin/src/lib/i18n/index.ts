// GM 后台中文化：一张集中的文案映射表（zh-*.ts）+ 一层很薄的翻译（本文件）。
//
// - 页面源码里的英文原样保留：它既是映射表的键，也是找不到译文时的回退显示，不用改任何组件。
// - 译文只替换屏幕上的文字（文本节点，以及 placeholder / title / aria-label / alt 属性）
//   和 confirm / alert / prompt 的提示语，不碰 API 路径、字段名、请求内容、权限与行为。
// - 想看回原来的英文：在浏览器控制台执行 localStorage.setItem('admin.lang', 'en') 后刷新
//   （执行 localStorage.removeItem('admin.lang') 恢复中文）。
import { zhA } from './zh-a'
import { zhB } from './zh-b'
import { zhC } from './zh-c'
import { zhD } from './zh-d'
import { zhE } from './zh-e'

export const zh: Record<string, string> = { ...zhA, ...zhB, ...zhC, ...zhD, ...zhE }

type Template = { re: RegExp; to: string; weight: number }

const exact = new Map<string, string>()
const templates: Template[] = []

const escape = (text: string) => text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')

// 带 {} 的键是短语模板：{} 匹配动态部分（名称、数字……），译文里按顺序（或 {1} {2}）放回
for (const [en, cn] of Object.entries(zh)) {
  if (!en.includes('{}')) {
    exact.set(en, cn)
    continue
  }
  const literal = en.replace(/\{\}/g, '')
  // 只有占位符、或开头的占位符紧贴着字母的键太宽，会误伤别的文字：不当模板用
  if (literal.trim().length < 3 || /^\{\}[A-Za-z]/.test(en)) continue
  templates.push({
    // 动态部分可以是空的（commander{} 的复数 s 在单数时是空串）
    re: new RegExp('^' + en.split('{}').map(escape).join('(.*?)') + '$', 's'),
    to: cn,
    weight: literal.length,
  })
}
// 写得最具体（固定文字最多）的先试
templates.sort((a, b) => b.weight - a.weight)

function lookup(key: string, depth = 0): string | undefined {
  const hit = exact.get(key)
  if (hit !== undefined) return hit
  if (depth > 1) return undefined
  for (const template of templates) {
    const match = template.re.exec(key)
    if (!match) continue
    // 动态部分本身若恰好是已知词（如舰种名）也一并翻译
    const args = match.slice(1).map((arg) => lookup(arg.trim(), depth + 1) ?? arg)
    let next = 0
    return template.to.replace(/\{(\d*)\}/g, (_, n: string) => (n ? args[Number(n) - 1] : args[next++]) ?? '')
  }
  return undefined
}

const cache = new Map<string, string>()

/** 把一段界面文字译成中文；映射表里没有的原样返回（保留首尾空白）。 */
export function translate(raw: string): string {
  const cached = cache.get(raw)
  if (cached !== undefined) return cached
  const key = raw.trim().replace(/\s+/g, ' ')
  let out = raw
  if (key && /[A-Za-z]/.test(key)) {
    const cn = lookup(key)
    if (cn !== undefined) out = raw.slice(0, raw.length - raw.trimStart().length) + cn + raw.slice(raw.trimEnd().length)
  }
  if (cache.size > 5000) cache.clear()
  cache.set(raw, out)
  return out
}

const ATTRS = ['placeholder', 'title', 'aria-label', 'alt']
const SKIP = new Set(['SCRIPT', 'STYLE', 'TEXTAREA', 'NOSCRIPT'])

function text(node: Text) {
  const parent = node.parentElement
  if (parent && SKIP.has(parent.tagName)) return
  const value = node.nodeValue ?? ''
  const out = translate(value)
  if (out !== value) node.nodeValue = out
}

function attributes(el: Element) {
  for (const name of ATTRS) {
    const value = el.getAttribute(name)
    if (!value) continue
    const out = translate(value)
    if (out !== value) el.setAttribute(name, out)
  }
}

function walk(node: Node) {
  if (node.nodeType === Node.TEXT_NODE) return text(node as Text)
  if (node.nodeType !== Node.ELEMENT_NODE) return
  const el = node as Element
  if (SKIP.has(el.tagName)) return
  attributes(el)
  for (const child of Array.from(el.childNodes)) walk(child)
}

let installed = false

/** 启用中文：翻译现有页面，之后跟着页面变化翻译，并翻译 confirm / alert / prompt 的提示语。 */
export function installZh() {
  if (installed || typeof document === 'undefined') return
  if (localStorage.getItem('admin.lang') === 'en') return
  installed = true
  document.documentElement.lang = 'zh-CN'
  new MutationObserver((records) => {
    for (const record of records) {
      if (record.type === 'childList') record.addedNodes.forEach(walk)
      else if (record.type === 'characterData') text(record.target as Text)
      else if (record.type === 'attributes') attributes(record.target as Element)
    }
  }).observe(document.documentElement, {
    subtree: true,
    childList: true,
    characterData: true,
    attributes: true,
    attributeFilter: ATTRS,
  })
  walk(document.documentElement)
  const { confirm, alert, prompt } = window
  window.confirm = (message?: string) => confirm.call(window, message === undefined ? message : translate(String(message)))
  window.alert = (message?: unknown) => alert.call(window, message === undefined ? message : translate(String(message)))
  window.prompt = (message?: string, value?: string) => prompt.call(window, message === undefined ? message : translate(String(message)), value)
}
