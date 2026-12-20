export const ConsentState = Object.freeze({
  UNKNOWN: 'unknown',
  GRANTED: 'granted',
  DENIED: 'denied',
})

export class ConsentController {
  constructor({ store, deletionStore, scopeKey, noticeVersion = 'v1' }) {
    this.store = store
    this.deletionStore = deletionStore
    this.scopeKey = scopeKey
    this.noticeVersion = noticeVersion
    this.state = ConsentState.UNKNOWN
    this.epoch = 0
    this.decidedAt = null
  }

  get canCollect() {
    return this.state === ConsentState.GRANTED
  }

  async load() {
    const choice = await this.store.read()
    if (!choice) {
      this.state = ConsentState.UNKNOWN
      return
    }
    this.state = choice.granted ? ConsentState.GRANTED : ConsentState.DENIED
    this.epoch = choice.epoch ?? 0
    this.decidedAt = choice.decidedAt ?? null
  }

  async optIn() {
    this.epoch += 1
    this.state = ConsentState.GRANTED
    this.decidedAt = new Date().toISOString()
    await this.store.write({
      granted: true,
      noticeVersion: this.noticeVersion,
      decidedAt: this.decidedAt,
      epoch: this.epoch,
    })
    return this.epoch
  }

  async optOut() {
    this.epoch += 1
    this.state = ConsentState.DENIED
    this.decidedAt = new Date().toISOString()
    await this.store.write({
      granted: false,
      noticeVersion: this.noticeVersion,
      decidedAt: this.decidedAt,
      epoch: this.epoch,
    })
    // 删除凭证与回执保存在独立 deletionStore，撤回时保留，供用户主动删除。
    return this.epoch
  }

  async deny() {
    if (this.state === ConsentState.DENIED) return this.epoch
    return this.optOut()
  }
}
