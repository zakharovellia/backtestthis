// Loader for the dashboard's TypeScript and TSX sources under node:test, plus
// a jsdom container for rendering. The project has no bundler-level test stack,
// so the harness compiles one file at a time with the TypeScript API the other
// tests already depend on, and stubs the modules a component must not touch:
// stylesheets, `import.meta`, and any module the caller hands in.
const fs = require('node:fs')
const path = require('node:path')
const Module = require('node:module')
const ts = require('typescript')

const SRC = path.resolve(__dirname, '../../src')

function resolveSource(request, parentFile) {
  let base = null
  if (request.startsWith('@/')) base = path.join(SRC, request.slice(2))
  else if (request.startsWith('.') && parentFile && parentFile.startsWith(SRC)) {
    base = path.resolve(path.dirname(parentFile), request)
  }
  if (!base) return null
  const candidates = [base, `${base}.ts`, `${base}.tsx`, `${base}/index.ts`, `${base}/index.tsx`]
  for (const candidate of candidates) {
    if (fs.existsSync(candidate) && fs.statSync(candidate).isFile()) return candidate
  }
  return null
}

function compile(source, filename) {
  return ts.transpileModule(source.replace(/\bimport\.meta\b/g, '__importMeta'), {
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      target: ts.ScriptTarget.ES2022,
      esModuleInterop: true,
      jsx: ts.JsxEmit.ReactJSX,
    },
  }).outputText
}

/**
 * Returns `load(relativePath, stubs)` which loads a dashboard module by its
 * path under `src/`, replacing `stubs`: exact request names map to a module
 * value, so a test can swap the API layer for a recording fake.
 */
function createLoader() {
  const cache = new Map()
  const stubRegistry = new Map()

  function load(request, parentFile) {
    if (request.endsWith('.css') || request.endsWith('.svg') || request.endsWith('.png')) {
      return {}
    }
    if (stubRegistry.has(request)) return stubRegistry.get(request)
    const resolved = resolveSource(request, parentFile)
    if (resolved) return loadFile(resolved)
    return Module.createRequire(parentFile ?? path.join(SRC, 'main.tsx'))(request)
  }

  function loadFile(filename) {
    if (cache.has(filename)) return cache.get(filename).exports
    const source = fs.readFileSync(filename, 'utf8')
    const module = { exports: {} }
    cache.set(filename, module)
    const requireFor = Module.createRequire(filename)
    const run = new Function(
      'exports',
      'require',
      'module',
      '__filename',
      '__dirname',
      '__importMeta',
      compile(source, filename),
    )
    run(
      module.exports,
      (request) => {
        if (request.endsWith('.css') || request.endsWith('.svg') || request.endsWith('.png')) {
          return {}
        }
        if (stubRegistry.has(request)) return stubRegistry.get(request)
        const resolved = resolveSource(request, filename)
        if (resolved) return loadFile(resolved)
        return requireFor(request)
      },
      module,
      filename,
      path.dirname(filename),
      { env: {} },
    )
    return module.exports
  }

  function load(relativePath, stubs = {}) {
    for (const [request, value] of Object.entries(stubs)) {
      stubRegistry.set(request, value)
    }
    return loadFile(path.resolve(SRC, relativePath))
  }

  return { load }
}

/**
 * Installs a jsdom window on the node globals React needs and returns the
 * container plus an `unmount` that stops timers and clears the document.
 */
function mount() {
  const { JSDOM } = require('jsdom')
  const dom = new JSDOM('<!doctype html><html><body><div id="root"></div></body></html>', {
    url: 'https://dashboard.test/#day',
    pretendToBeVisual: true,
  })
  const previous = {}
  const globals = [
    'window',
    'document',
    'navigator',
    'localStorage',
    'HTMLElement',
    'Node',
    'MutationObserver',
    'requestAnimationFrame',
    'cancelAnimationFrame',
    'matchMedia',
    'getComputedStyle',
  ]
  for (const name of globals) {
    previous[name] = globalThis[name]
    if (name === 'localStorage') globalThis[name] = dom.window.localStorage
    else if (name in dom.window) globalThis[name] = dom.window[name]
  }
  globalThis.IS_REACT_ACT_ENVIRONMENT = true
  const container = dom.window.document.getElementById('root')

  return {
    dom,
    window: dom.window,
    document: dom.window.document,
    container,
    restore() {
      for (const name of globals) {
        if (previous[name] === undefined) delete globalThis[name]
        else globalThis[name] = previous[name]
      }
      delete globalThis.IS_REACT_ACT_ENVIRONMENT
      dom.window.close()
    },
  }
}

module.exports = { createLoader, mount }
