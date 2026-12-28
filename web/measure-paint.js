// 在本地测试页面的 DevTools Snippets 中运行。只输出耗时。
(() => {
  window.stopAgentPaintProbe?.()
  const controller = new AbortController()
  const options = { capture: true, signal: controller.signal }
  let pending
  function begin(name, ready) {
    const start = performance.now()
    const sample = { name, ready, start }
    pending = sample
    setTimeout(() => {
      if (pending !== sample) return
      pending = undefined
      console.warn(name, '10 秒未观察到目标')
    }, 10000)
  }
  document.addEventListener('submit', event => {
    const button = event.target.querySelector('.send-btn:enabled')
    if (button) begin('发送反馈', () => button.disabled || document.querySelector('.composer-box .btn-danger'))
  }, options)
  const visibleMarker = marker => Array.from(document.querySelectorAll('.timeline [data-row]')).some(row => {
    const rect = row.getBoundingClientRect()
    const view = row.closest('.console-scroll').getBoundingClientRect()
    return rect.bottom > view.top && rect.top < view.bottom && row.textContent.includes(marker)
  })
  document.addEventListener('click', event => {
    if (event.target.closest('.session-item-btn') && !visibleMarker('PERF-LAST')) {
      begin('长会话首屏', () => visibleMarker('PERF-LAST'))
    }
  }, options)
  window.addEventListener('online', () => {
    if (!visibleMarker('PERF-REPLAY')) begin('重连恢复', () => visibleMarker('PERF-REPLAY'))
  }, options)
  const observer = new MutationObserver(() => {
    const sample = pending
    if (!sample || sample.scheduled || !sample.ready()) return
    sample.scheduled = true
    requestAnimationFrame(() => requestAnimationFrame(() => {
      if (pending !== sample) return
      sample.scheduled = false
      if (!sample.ready()) return
      console.log(sample.name, (performance.now() - sample.start).toFixed(2), 'ms')
      pending = undefined
    }))
  })
  observer.observe(document.body, { subtree: true, childList: true, attributes: true, characterData: true })
  window.stopAgentPaintProbe = () => {
    pending = undefined
    controller.abort()
    observer.disconnect()
  }
})()
