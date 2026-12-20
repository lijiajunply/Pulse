#!/usr/bin/env node
import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { dirname, join, resolve } from 'node:path'
import { Validator } from '../src/validator.mjs'

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../../..')
const base = join(root, 'packages/fixtures/v1')
const manifest = JSON.parse(readFileSync(join(base, 'manifest.json'), 'utf8'))
let failures = 0

for (const fx of manifest.fixtures) {
  const body = readFileSync(join(base, fx.file), 'utf8')
  const v = new Validator({
    project: fx.project,
    source: fx.source,
    now: manifest.now,
    disabled: fx.disabled ?? [],
    deletedSubjects: fx.deleted_subjects ?? [],
  })
  const parsed = v.parseEnvelope(body)
  const fail = (msg) => {
    failures += 1
    console.error(`FAIL ${fx.name}: ${msg}`)
  }
  if (fx.expect.http_status >= 400) {
    if (!parsed.error) {
      fail('expected envelope error')
      continue
    }
    if (parsed.error.status !== fx.expect.http_status) fail(`status ${parsed.error.status} != ${fx.expect.http_status}`)
    if (fx.expect.code && parsed.error.code !== fx.expect.code) fail(`code ${parsed.error.code} != ${fx.expect.code}`)
    if (fx.expect.field && parsed.error.field !== fx.expect.field) fail(`field ${parsed.error.field} != ${fx.expect.field}`)
    continue
  }
  if (parsed.error) {
    fail(`unexpected envelope error ${JSON.stringify(parsed.error)}`)
    continue
  }
  const res = v.validateEvents(parsed.batch)
  if (
    res.accepted !== fx.expect.accepted ||
    res.duplicated !== fx.expect.duplicated ||
    res.rejected !== fx.expect.rejected
  ) {
    fail(`counts ${res.accepted}/${res.duplicated}/${res.rejected} != ${fx.expect.accepted}/${fx.expect.duplicated}/${fx.expect.rejected}`)
  }
  if (res.results.length !== fx.expect.results.length) {
    fail(`results length ${res.results.length} != ${fx.expect.results.length}`)
    continue
  }
  fx.expect.results.forEach((want, i) => {
    const got = res.results[i]
    if (got.index !== want.index || got.status !== want.status) fail(`result[${i}] ${JSON.stringify(got)}`)
    if (want.reason && got.reason !== want.reason) fail(`result[${i}] reason ${got.reason} != ${want.reason}`)
    if (want.field && got.field !== want.field) fail(`result[${i}] field ${got.field} != ${want.field}`)
  })
}
if (failures > 0) {
  console.error(`${failures} fixture check(s) failed`)
  process.exit(1)
}
console.log(`fixtures ok: ${manifest.fixtures.length} cases, catalog ${manifest.catalog_version}`)
