// Browser-pane shim: 纯 Web 版没有原生 webview 覆盖层，这里把
// browser_screenshot 的画面画进 .browser-host，并把点击/滚动转发成
// browser_cdp_click_at / browser_cdp_scroll。
//
// 安装方式：在 __TAURI_INTERNALS__ 定义之后调用 installBrowserShim()。
        function installBrowserShim(invokeFn) {
          var state = { id: null, timer: null, lastShot: 0, busy: false, imgEl: null, wrap: null }

          function pickId() {
            return state.id
          }

          // 拦截 invoke 只在浏览器命令上打标记，避免改业务代码。
          var rawInvoke = invokeFn
          function wrappedInvoke(cmd, args) {
            try {
              if (cmd === 'browser_open' && args && args.id) {
                closeStream()
                state.id = String(args.id)
                schedule(120)
              } else if (cmd === 'browser_close' && args && args.id && state.id === String(args.id)) {
                state.id = null
                teardown()
              }
            } catch (e) {}
            return rawInvoke(cmd, args)
          }
          window.__TAURI_INTERNALS__.invoke = wrappedInvoke

          function hostEl() {
            var list = document.querySelectorAll('.browser-host')
            for (var i = 0; i < list.length; i++) {
              var box = list[i].getBoundingClientRect()
              if (box.width > 40 && box.height > 40) return list[i]
            }
            return null
          }

          function ensureSurface(host) {
            if (state.wrap && state.wrap.parentNode === host) return state.wrap
            var wrap = document.createElement('div')
            wrap.setAttribute('data-zerror-web-browser', '1')
            wrap.style.cssText = [
              'position:absolute', 'inset:0', 'overflow:hidden',
              'background:#fff', 'display:flex', 'align-items:center', 'justify-content:center',
              'cursor:default', 'user-select:none'
            ].join(';')
            var img = document.createElement('img')
            img.style.cssText = 'width:100%;height:100%;object-fit:contain;object-position:top center;display:block'
            img.draggable = false
            wrap.appendChild(img)

            var hint = document.createElement('div')
            hint.className = 'zerror-web-browser-hint'
            hint.style.cssText = [
              'position:absolute', 'left:8px', 'bottom:8px', 'padding:2px 8px',
              'border-radius:10px', 'background:rgba(0,0,0,.55)', 'color:#fff',
              'font-size:11px', 'pointer-events:none', 'line-height:1.6'
            ].join(';')
            hint.textContent = '纯 Web 镜像 · 点击会转发到页面'
            wrap.appendChild(hint)

            wrap.addEventListener('click', function (event) {
              var id = pickId()
              if (!id || !state.imgEl) return
              var rect = state.imgEl.getBoundingClientRect()
              var natural = state.imgEl.naturalWidth || 1440
              var naturalH = state.imgEl.naturalHeight || 900
              var shownW = rect.width
              var shownH = rect.height
              if (shownW <= 0 || shownH <= 0) return
              var x = Math.round((event.clientX - rect.left) / shownW * natural)
              var y = Math.round((event.clientY - rect.top) / shownH * naturalH)
              if (x < 0 || y < 0 || x > natural || y > naturalH) return
              wrappedInvoke('browser_cdp_click_at', { id: id, x: x, y: y }).catch(function () {})
              schedule(260)
            }, true)

            wrap.addEventListener('wheel', function (event) {
              var id = pickId()
              if (!id) return
              event.preventDefault()
              var delta = Math.max(-1200, Math.min(1200, event.deltaY || 0))
              wrappedInvoke('browser_cdp_scroll', { id: id, deltaY: delta }).catch(function () {})
              schedule(320)
            }, { passive: false, capture: true })

            host.style.position = host.style.position || 'relative'
            host.appendChild(wrap)
            state.wrap = wrap
            state.imgEl = img
            return wrap
          }

          function teardown() {
            closeStream()
            if (state.wrap && state.wrap.parentNode) state.wrap.parentNode.removeChild(state.wrap)
            state.wrap = null
            state.imgEl = null
            if (state.timer) { clearTimeout(state.timer); state.timer = null }
          }

          function schedule(delay) {
            if (state.timer) clearTimeout(state.timer)
            state.timer = setTimeout(tick, delay || 700)
          }

          // SSE 推流优先进；不可用或断流时退回轮询截图。
          function connectStream(id) {
            if (state.es || !window.EventSource) return
            try {
              var base = (document.querySelector('base') && document.querySelector('base').href) || '/'
              var url = new URL('api/browser/stream?id=' + encodeURIComponent(id), base).toString()
              var es = new EventSource(url)
              state.es = es
              state.streamStart = Date.now()
              es.onmessage = function (event) {
                state.streamOk = true
                state.frames = (state.frames || 0) + 1
                if (state.imgEl && event.data && state.imgEl.getAttribute('src') !== event.data) {
                  state.imgEl.setAttribute('src', event.data)
                }
                if (state.timer) { clearTimeout(state.timer); state.timer = null }
              }
              es.onerror = function () { closeStream(); schedule(300) }
            } catch (e) { schedule(600) }
          }

          function closeStream() {
            if (state.es) { try { state.es.close() } catch (e) {} }
            state.es = null
            state.streamOk = false
          }

          function tick() {
            state.timer = null
            var id = pickId()
            if (!id) { closeStream(); schedule(1200); return }
            var host = hostEl()
            if (!host) { schedule(900); return }
            ensureSurface(host)
            connectStream(id)
            if (state.es) {
              // 推流若 1.6 秒还没来第一帧，说明这台 Chrome 不支持，退回轮询。
              if (!state.streamOk && state.streamStart && Date.now() - state.streamStart > 1600) {
                closeStream()
              } else {
                schedule(600)
                return
              }
            }
            if (state.busy) { schedule(400); return }
            state.busy = true
            wrappedInvoke('browser_screenshot', { id: id })
              .then(function (shot) {
                if (!shot || !shot.image || shot.image.indexOf('data:image/') !== 0) {
                  schedule(1200)
                  return
                }
                if (state.imgEl && state.imgEl.getAttribute('src') !== shot.image) {
                  state.imgEl.setAttribute('src', shot.image)
                }
                schedule(180)
              })
              .catch(function () { schedule(1500) })
              .then(function () { state.busy = false })
          }

          // 页面切换（标签页/路由）后重新挂载画面。
          var observer = new MutationObserver(function () {
            if (!pickId()) return
            var host = hostEl()
            if (host && (!state.wrap || state.wrap.parentNode !== host)) schedule(150)
          })
          observer.observe(document.documentElement, { childList: true, subtree: true })

          schedule(600)
          window.__ZERROR_BROWSER_SHIM__ = true
        }
