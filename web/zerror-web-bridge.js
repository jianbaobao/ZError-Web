(function () {
        if (window.__TAURI_INTERNALS__) return

        var base = (function () {
          var b = document.querySelector('base[href]')
          if (b) return b.getAttribute('href')
          var p = location.pathname
          var marker = '/vnc_lite.html'
          if (p.slice(-marker.length) === marker) return p.slice(0, -marker.length + 1)
          return p.replace(/[^/]*$/, '')
        })()
        if (base.slice(-1) !== '/') base += '/'

        var apiURL = base + 'api/invoke'

        var cbId = 1
        var callbacks = {}

        function transformCallback(callback, once) {
          var id = cbId++
          callbacks[id] = { fn: callback, once: !!once }
          window['_' + id] = function (payload) {
            var entry = callbacks[id]
            if (!entry) return
            if (entry.once) delete callbacks[id]
            try {
              entry.fn(payload)
            } catch (e) {
              console.error('[zerror-web] callback failed', e)
            }
          }
          return id
        }

        function unregisterCallback(id) {
          delete callbacks[id]
        }

        // 插件命令（fs / dialog / clipboard…）在浏览器里没有对应的原生能力。
        // 能实现的用 Web API 顶上，实现不了的返回可被上层 catch 的错误，
        // 避免整个页面崩溃。
        function unsupported(cmd) {
          return Promise.reject(new Error('web 环境不支持该命令: ' + cmd))
        }

        function pluginInvoke(cmd, args) {
          var name = cmd.slice('plugin:'.length)
          var bar = name.indexOf('|')
          var plugin = name.slice(0, bar)
          var op = name.slice(bar + 1)
          args = args || {}

          if (plugin === 'event') {
            // 事件总线在纯 Web 下没有后端推送源，注册即成功、不再回调。
            if (op === 'listen' || op === 'listen_any') return Promise.resolve(0)
            if (op === 'unlisten') return Promise.resolve(null)
            if (op === 'emit' || op === 'emit_to') return Promise.resolve(null)
            return Promise.resolve(null)
          }
          if (plugin === 'window' || plugin === 'webview' || plugin === 'webviewWindow') {
            if (op === 'is_maximized' || op === 'is_minimized' || op === 'is_fullscreen') {
              return Promise.resolve(false)
            }
            if (op === 'scale_factor') return Promise.resolve(1)
            if (op === 'inner_size' || op === 'outer_size') {
              return Promise.resolve({ width: window.innerWidth, height: window.innerHeight })
            }
            if (op === 'inner_position' || op === 'outer_position') {
              return Promise.resolve({ x: 0, y: 0 })
            }
            return Promise.resolve(null)
          }
          if (plugin === 'http') {
            if (op === 'fetch_cancel') return Promise.resolve(null)
            if (op === 'fetch') {
              return fetch(args.url, {
                method: args.method || 'GET',
                headers: args.headers || {},
                body: args.body || undefined,
                signal: args.signal,
              })
                .then(function (resp) {
                  return resp.arrayBuffer().then(function (buf) {
                    var bytes = Array.from(new Uint8Array(buf))
                    var headers = {}
                    resp.headers.forEach(function (v, k) {
                      headers[k] = v
                    })
                    return Promise.resolve({ status: resp.status, headers: headers, body: bytes })
                  })
                })
                .catch(function (e) {
                  throw new Error('网络请求失败: ' + (e && e.message ? e.message : e))
                })
            }
            return unsupported(cmd)
          }
          if (plugin === 'clipboard-manager') {
            if (op === 'write_text' && navigator.clipboard) {
              return navigator.clipboard.writeText(args.text || '').then(function () {
                return null
              })
            }
            if (op === 'read_text' && navigator.clipboard) {
              return navigator.clipboard.readText()
            }
            return Promise.resolve(null)
          }
          if (plugin === 'opener') {
            if (op === 'open_url' && args.url) {
              window.open(args.url, '_blank', 'noopener')
            }
            return Promise.resolve(null)
          }
          if (plugin === 'dialog') {
            // 原生文件框在 Web 端由页面内的 <input type=file> 承担。
            if (op === 'open' || op === 'save') return Promise.resolve(null)
            return Promise.resolve(null)
          }
          return unsupported(cmd)
        }

        function invoke(cmd, args, options) {
          if (typeof cmd !== 'string') return unsupported(String(cmd))
          if (cmd.indexOf('plugin:') === 0) return pluginInvoke(cmd, args)
          return fetch(apiURL, {
            method: 'POST',
            credentials: 'same-origin',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ cmd: cmd, args: args || {} }),
          }).then(function (r) {
            return r.text().then(function (text) {
              var data = null
              if (text) {
                try {
                  data = JSON.parse(text)
                } catch (e) {
                  data = null
                }
              }
              if (!r.ok) {
                var message = (data && (data.error || data.message)) || text || r.statusText
                throw new Error(message)
              }
              return data
            })
          })
        }

        function convertFileSrc(filePath) {
          return filePath
        }

        window.__TAURI_INTERNALS__ = {
          invoke: invoke,
          transformCallback: transformCallback,
          unregisterCallback: unregisterCallback,
          convertFileSrc: convertFileSrc,
          callbacks: callbacks,
          metadata: { currentWindow: { label: 'main' }, currentWebview: { label: 'main' } },
        }
        // 事件插件的外部接口：纯 Web 下没有后端推送源，注册即视为成功。
        window.__TAURI_EVENT_PLUGIN_INTERNALS__ = {
          unregisterListener: function () {},
        }
        window.__ZERROR_WEB__ = true
      })()
