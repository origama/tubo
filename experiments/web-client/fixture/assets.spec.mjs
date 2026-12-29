// Generate a real Playwright HTML report from offline checks, without traces or secrets.
import { test, expect } from 'playwright/test'
import { readFileSync } from 'node:fs'
const load = name => readFileSync(new URL('../lab/site/'+name, import.meta.url), 'utf8')

test('Dashboard privata', () => {
  const html=load('index.html')
  expect(html).toContain('/dashboard.js')
  expect(html).toContain('/style.css')
  expect(load('dashboard.js')).toContain('Promise.all')
})
test('Galleria privata', () => {
  expect(load('gallery.html').match(/<img /g)).toHaveLength(3)
  expect(load('coast.svg')).toContain('<svg')
})
