// Регрессия: pingHealth() опрашивает /health, а nginx проксировал только /api/.
// Запрос /health проваливался в try_files, отдавал index.html с кодом 200, и
// статус API в шапке показывал "ok" при упавшем backend.
const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const test = require('node:test')

const nginxConf = fs.readFileSync(path.resolve(__dirname, '../nginx.conf'), 'utf8')
const clientSource = fs.readFileSync(path.resolve(__dirname, '../src/api/client.ts'), 'utf8')

function locationBlock(match) {
  const start = nginxConf.indexOf(match)
  assert.notEqual(start, -1, `в nginx.conf нет блока ${match}`)
  return nginxConf.slice(start, nginxConf.indexOf('}', start) + 1)
}

test('health запрос дашборда идёт на /health', () => {
  assert.match(clientSource, /apiClient\.get(?:<[^>]+>)?\('\/health'/)
})

test('nginx проксирует /health на backend, а не отдаёт SPA', () => {
  const health = locationBlock('location = /health {')
  assert.match(health, /proxy_pass http:\/\/backend:8080;/)
  assert.doesNotMatch(health, /try_files/)
})

test('SPA-роутинг, /version.json и прокси /api/ остались на месте', () => {
  assert.match(locationBlock('location = /version.json {'), /Cache-Control "no-store"/)
  assert.match(locationBlock('location ^~ /api/ {'), /proxy_pass http:\/\/backend:8080;/)
  assert.match(locationBlock('location / {'), /try_files \$uri \$uri\.html \$uri\/ \/index\.html;/)
})
