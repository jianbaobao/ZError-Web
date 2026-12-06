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

        // ---- 剪贴板（阶段 B / B4）----
        // navigator.clipboard 只在安全上下文存在：127.0.0.1 算安全，
        // 但飞牛/局域网用 http://<ip>:<port> 打开时它是 undefined。
        // 因此写入必须有 execCommand 兜底，否则「复制答案」会静默失效。
        function copyText(text) {
          if (navigator.clipboard && window.isSecureContext) {
            return navigator.clipboard.writeText(text).catch(function () {
              return legacyCopy(text)
            })
          }
          return legacyCopy(text)
        }

        function legacyCopy(text) {
          try {
            var area = document.createElement('textarea')
            area.value = text
            area.setAttribute('readonly', '')
            area.style.cssText = 'position:fixed;left:-9999px;top:0;opacity:0'
            document.body.appendChild(area)
            var selection = document.getSelection()
            var previous = selection && selection.rangeCount > 0 ? selection.getRangeAt(0) : null
            area.select()
            area.setSelectionRange(0, area.value.length)
            var ok = false
            try { ok = document.execCommand('copy') } catch (e) { ok = false }
            document.body.removeChild(area)
            if (previous && selection) {
              selection.removeAllRanges()
              selection.addRange(previous)
            }
            if (!ok) throw new Error('浏览器拒绝了复制操作')
            return null
          } catch (error) {
            throw new Error('复制失败：' + (error && error.message ? error.message : error))
          }
        }

        function readClipboardText() {
          if (navigator.clipboard && window.isSecureContext) {
            return navigator.clipboard.readText().catch(function () { return '' })
          }
          // 非安全上下文读不到剪贴板，返回空串让调用方按「无内容」处理。
          return Promise.resolve('')
        }

        // 插件命令（fs / dialog / clipboard…）在浏览器里没有对应的原生能力。
        // 能实现的用 Web API 顶上，实现不了的返回可被上层 catch 的错误，
        // 避免整个页面崩溃。
        function unsupported(cmd) {
          return Promise.reject(new Error('web 环境不支持该命令: ' + cmd))
        }

        // ---- 文件桥（阶段 B / B2）----
        // 桌面端读写真实路径；浏览器里改为：选文件 → 上传到 /api/files →
        // 拿到 web-file://<id> 句柄 → read_file 再取回字节。
        var saveNames = {}
        var saveSeq = 0

        function pickFile(args) {
          return new Promise(function (resolve, reject) {
            var input = document.createElement('input')
            input.type = 'file'
            input.style.position = 'fixed'
            input.style.left = '-9999px'
            if (args && args.filters && args.filters.length) {
              var exts = []
              args.filters.forEach(function (f) {
                ;(f.extensions || []).forEach(function (e) {
                  exts.push('.' + e)
                })
              })
              if (exts.length) input.accept = exts.join(',')
            }
            if (args && args.multiple) input.multiple = true
            input.addEventListener('change', function () {
              var files = Array.prototype.slice.call(input.files || [])
              input.remove()
              if (!files.length) {
                resolve(args && args.multiple ? [] : null)
                return
              }
              var uploads = files.map(uploadFile)
              Promise.all(uploads)
                .then(function (handles) {
                  resolve(args && args.multiple ? handles : handles[0])
                })
                .catch(reject)
            })
            document.body.appendChild(input)
            input.click()
          })
        }

        function uploadFile(file) {
          return fetch(base + 'api/files?name=' + encodeURIComponent(file.name), {
            method: 'POST',
            credentials: 'same-origin',
            headers: { 'Content-Type': 'application/octet-stream' },
            body: file,
          })
            .then(function (r) {
              return r.text().then(function (t) {
                var data = null
                try {
                  data = JSON.parse(t)
                } catch (e) {}
                if (!r.ok) throw new Error((data && data.error) || '上传失败')
                return 'web-file://' + data.id
              })
            })
        }

        function fileID(path) {
          return String(path).slice('web-file://'.length)
        }

        // ---- 网络桥（阶段 B / B3）----
        // 服务端代发请求，规避第三方 API 的 CORS 限制。
        function toText(body) {
          if (body == null) return ''
          if (typeof body === 'string') return body
          if (body instanceof ArrayBuffer) return new TextDecoder().decode(new Uint8Array(body))
          if (ArrayBuffer.isView(body)) return new TextDecoder().decode(body)
          try {
            return JSON.stringify(body)
          } catch (e) {
            return String(body)
          }
        }

        function relayFetch(args) {
          args = args || {}
          var headers = {}
          var raw = args.headers || {}
          Object.keys(raw).forEach(function (k) {
            var v = raw[k]
            headers[k] = typeof v === 'string' ? v : String(v)
          })
          var payload = {
            url: args.url,
            method: args.method || 'GET',
            headers: headers,
            body: toText(args.body),
            base64: false,
          }
          return fetch(base + 'api/proxy', {
            method: 'POST',
            credentials: 'same-origin',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(payload),
          })
            .then(function (r) {
              return r.text().then(function (t) {
                var data = null
                try {
                  data = JSON.parse(t)
                } catch (e) {}
                if (!r.ok) {
                  throw new Error((data && data.error) || '代理请求失败: ' + r.status)
                }
                var bodyOut
                if (data.base64) {
                  var bin = atob(data.body || '')
                  var bytes = new Uint8Array(bin.length)
                  for (var i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i)
                  bodyOut = bytes.buffer
                } else {
                  bodyOut = new TextEncoder().encode(data.body || '').buffer
                }
                return {
                  status: data.status,
                  statusText: '',
                  headers: data.headers || {},
                  url: data.url || args.url,
                  body: bodyOut,
                  ok: data.status >= 200 && data.status < 300,
                  async arrayBuffer() {
                    return bodyOut
                  },
                  async text() {
                    return new TextDecoder().decode(new Uint8Array(bodyOut))
                  },
                  async json() {
                    return JSON.parse(new TextDecoder().decode(new Uint8Array(bodyOut)))
                  },
                }
              })
            })
            .catch(function (e) {
              throw new Error('网络请求失败: ' + (e && e.message ? e.message : e))
            })
        }

        function downloadByID(id, name) {
          var a = document.createElement('a')
          a.href = base + 'api/files/' + encodeURIComponent(id)
          a.download = name || ''
          document.body.appendChild(a)
          a.click()
          a.remove()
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
              // 第三方 API 基本不发 CORS 头，浏览器直连会被拦。
              // 改由服务端代发：POST /api/proxy。
              return relayFetch(args)
            }
            return unsupported(cmd)
          }
          if (plugin === 'clipboard-manager') {
            var text = String(args.text == null ? '' : args.text)
            if (op === 'write_text') return copyText(text)
            if (op === 'read_text') return readClipboardText()
            return Promise.resolve(null)
          }
          if (plugin === 'opener') {
            if (op === 'open_url' && args.url) {
              window.open(args.url, '_blank', 'noopener')
            }
            return Promise.resolve(null)
          }
          if (plugin === 'dialog') {
            if (op === 'open') return pickFile(args)
            if (op === 'save') {
              var sid = 'save-' + ++saveSeq
              var sname = args.defaultPath ? String(args.defaultPath).split(/[\\/]/).pop() : 'download.txt'
              saveNames[sid] = sname
              return Promise.resolve('web-save://' + sid + '/' + sname)
            }
            return Promise.resolve(null)
          }
          if (plugin === 'fs') {
            if (op === 'read_file') {
              var p = String(args.path || '')
              if (p.indexOf('web-file://') === 0) {
                return fetch(base + 'api/files/' + encodeURIComponent(fileID(p)), {
                  credentials: 'same-origin',
                }).then(function (r) {
                  if (!r.ok) throw new Error('读取文件失败: ' + r.status)
                  return r.arrayBuffer().then(function (buf) {
                    return Array.from(new Uint8Array(buf))
                  })
                })
              }
              return unsupported(cmd)
            }
            if (op === 'read_text_file') {
              var tp = String(args.path || '')
              if (tp.indexOf('web-file://') === 0) {
                return fetch(base + 'api/files/' + encodeURIComponent(fileID(tp)), {
                  credentials: 'same-origin',
                }).then(function (r) {
                  if (!r.ok) throw new Error('读取文件失败: ' + r.status)
                  return r.text()
                })
              }
              return unsupported(cmd)
            }
            if (op === 'write_file' || op === 'write_text_file') {
              var wp = String(args.path || '')
              if (wp.indexOf('web-save://') === 0) {
                var fname = wp.split('/').pop()
                var blob =
                  op === 'write_text_file'
                    ? new Blob([String(args.data == null ? '' : args.data)])
                    : new Blob([new Uint8Array(args.data || [])])
                return fetch(base + 'api/files?name=' + encodeURIComponent(fname), {
                  method: 'POST',
                  credentials: 'same-origin',
                  headers: { 'Content-Type': 'application/octet-stream' },
                  body: blob,
                })
                  .then(function (r) {
                    return r.json()
                  })
                  .then(function (meta) {
                    downloadByID(meta.id, meta.name)
                    return null
                  })
              }
              return unsupported(cmd)
            }
            if (op === 'exists') return Promise.resolve(false)
            if (op === 'mkdir') return Promise.resolve(null)
            if (op === 'remove') return Promise.resolve(null)
            return unsupported(cmd)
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
