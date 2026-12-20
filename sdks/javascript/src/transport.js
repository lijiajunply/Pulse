export class HttpTransport {
  constructor({ baseUrl, apiKey, fetchImpl = globalThis.fetch, timeoutMs = 10000 } = {}) {
    this.baseUrl = String(baseUrl ?? '').replace(/\/$/, '')
    this.apiKey = apiKey
    this.fetchImpl = fetchImpl
    this.timeoutMs = timeoutMs
  }

  _headers(headers = {}) {
    const out = { Accept: 'application/json', ...headers }
    if (this.apiKey && !out['X-Pulse-Key']) out['X-Pulse-Key'] = this.apiKey
    return out
  }

  async postJson(path, { headers = {}, body, timeoutMs = this.timeoutMs } = {}) {
    if (typeof this.fetchImpl !== 'function') {
      return { status: null, json: null, text: null, headers: {}, error: new Error('fetch unavailable') }
    }
    const controller = typeof AbortController !== 'undefined' ? new AbortController() : null
    const timer = controller ? setTimeout(() => controller.abort(), timeoutMs) : null
    try {
      const resp = await this.fetchImpl(`${this.baseUrl}${path}`, {
        method: 'POST',
        headers: this._headers({ 'Content-Type': 'application/json', ...headers }),
        body,
        signal: controller?.signal,
        credentials: 'omit',
      })
      const text = await resp.text()
      let json = null
      try {
        json = text ? JSON.parse(text) : null
      } catch {
        json = null
      }
      const lower = {}
      resp.headers?.forEach?.((value, key) => {
        lower[key.toLowerCase()] = value
      })
      return { status: resp.status, json, text, headers: lower, error: null }
    } catch (error) {
      return { status: null, json: null, text: null, headers: {}, error }
    } finally {
      if (timer) clearTimeout(timer)
    }
  }

  async get(path, { headers = {}, timeoutMs = this.timeoutMs } = {}) {
    if (typeof this.fetchImpl !== 'function') {
      return { status: null, json: null, text: null, headers: {}, error: new Error('fetch unavailable') }
    }
    const controller = typeof AbortController !== 'undefined' ? new AbortController() : null
    const timer = controller ? setTimeout(() => controller.abort(), timeoutMs) : null
    try {
      const resp = await this.fetchImpl(`${this.baseUrl}${path}`, {
        method: 'GET',
        headers: this._headers(headers),
        signal: controller?.signal,
        credentials: 'omit',
      })
      const text = await resp.text()
      let json = null
      try {
        json = text ? JSON.parse(text) : null
      } catch {
        json = null
      }
      const lower = {}
      resp.headers?.forEach?.((value, key) => {
        lower[key.toLowerCase()] = value
      })
      return { status: resp.status, json, text, headers: lower, error: null }
    } catch (error) {
      return { status: null, json: null, text: null, headers: {}, error }
    } finally {
      if (timer) clearTimeout(timer)
    }
  }
}
