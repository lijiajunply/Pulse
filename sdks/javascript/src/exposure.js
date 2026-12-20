import { randomUuid } from './random.js'

// 曝光辅助：单卡可见面积 ≥50% 且连续 1000ms 才计一次；离屏/遮挡/后台重置未完成计时。
// 列表展示用本地内容键去重；手动刷新生成新展示；exposureId 仅随机 UUID 供点击透传。
export class ExposureTracker {
  constructor({
    minVisibleRatio = 0.5,
    minDurationMs = 1000,
    now = () => Date.now(),
    idGenerator = randomUuid,
    onExposed,
  } = {}) {
    this.minVisibleRatio = minVisibleRatio
    this.minDurationMs = minDurationMs
    this.now = now
    this.idGenerator = idGenerator
    this.onExposed = onExposed ?? (() => {})
    this.generation = 0
    this.seenContentKeys = new Map() // contentKey -> exposureId
    this.pending = new Map() // elementKey -> {startedAt, exposureId, contentKey, ratio}
    this.exposureByContentKey = new Map()
  }

  // 手动刷新/重新加载列表：新的列表展示，清空本地内容键去重。
  refresh() {
    this.generation += 1
    this.seenContentKeys.clear()
    this.exposureByContentKey.clear()
    this.pending.clear()
  }

  setVisibility(elementKey, { contentKey, visibleRatio, at = this.now(), metadata = {} } = {}) {
    if (visibleRatio < this.minVisibleRatio) {
      this.pending.delete(elementKey)
      return
    }
    if (this.seenContentKeys.has(contentKey)) {
      this.pending.delete(elementKey)
      return
    }
    const existing = this.pending.get(elementKey)
    if (!existing || existing.contentKey !== contentKey) {
      this.pending.set(elementKey, {
        contentKey,
        startedAt: at,
        exposureId: this.idGenerator(),
        metadata,
      })
      return
    }
    if (at - existing.startedAt >= this.minDurationMs) {
      const entry = this.pending.get(elementKey)
      this.pending.delete(elementKey)
      if (this.seenContentKeys.has(contentKey)) return
      const exposureId = entry.exposureId
      this.seenContentKeys.set(contentKey, exposureId)
      this.exposureByContentKey.set(exposureId, { contentKey, exposedAt: at, ...entry.metadata })
      this.onExposed({ exposureId, contentKey, exposedAt: at, metadata: entry.metadata })
    }
  }

  elementHidden(elementKey) {
    this.pending.delete(elementKey)
  }

  background() {
    // 进入后台重置所有未完成计时；已曝光的 exposure_id 保留供点击透传。
    this.pending.clear()
  }

  // 点击时取匹配 exposure_id；曝光前快点返回 null（排除在匹配点击率外但仍可报告详情）。
  resolveClick(exposureId) {
    if (!exposureId) return null
    return this.exposureByContentKey.get(exposureId) ?? null
  }
}
