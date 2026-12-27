import test from 'node:test'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import vm from 'node:vm'

test('Web Push opens only same-origin task and approval links', async () => {
  const listeners = {}
  let notice, opened
  const self = {
    addEventListener: (name, fn) => { listeners[name] = fn },
    registration: { showNotification: (title, options) => { notice = options } },
    clients: { openWindow: url => { opened = url } },
  }
  vm.runInNewContext(readFileSync(new URL('./public/sw.js', import.meta.url), 'utf8'), { self, URL })
  for (const hash of ['#task=task_123', '#approval=apr_456', '#bad=1']) {
    notice = undefined
    listeners.push({ data: { json: () => ({ Title: '通知', URL: 'https://example.invalid/' + hash }) }, waitUntil() {} })
    if (hash === '#bad=1') assert.equal(notice, undefined)
    else {
      listeners.notificationclick({ notification: { ...notice, close() {} }, waitUntil() {} })
      assert.equal(opened, '/' + hash)
    }
  }
})
