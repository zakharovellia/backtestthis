const path = require('node:path')
const React = require('react')
const { createLoader, mount } = require('./tsx.cjs')

/**
 * Renders a dashboard view in jsdom with the API layer replaced by a
 * scripted backend. Every mutating test therefore asserts both the request
 * the button produced and the markup it re-rendered.
 */
function createBackend(initial) {
  const state = {
    jobs: initial.jobs ?? [],
    systemJobs: initial.systemJobs ?? [],
    types: initial.types ?? [],
    providers: initial.providers ?? [],
    runs: initial.runs ?? {},
    requests: [],
  }
  const backend = {
    state,
    fetchJobs: async () => {
      state.requests.push({ call: 'fetchJobs' })
      return { jobs: [...state.jobs], systemJobs: [...state.systemJobs] }
    },
    fetchJobTypes: async () => {
      state.requests.push({ call: 'fetchJobTypes' })
      return [...state.types]
    },
    fetchProviderSettings: async () => {
      state.requests.push({ call: 'fetchProviderSettings' })
      return { providers: [...state.providers], connections: [] }
    },
    fetchJobRuns: async (query) => {
      state.requests.push({ call: 'fetchJobRuns', query })
      return [...(state.runs[query.jobId] ?? [])]
    },
    fetchRun: async (runId) => {
      state.requests.push({ call: 'fetchRun', runId })
      const live = state.liveRuns?.[runId]
      if (live) return live.shift ? live.shift() : live
      for (const list of Object.values(state.runs)) {
        const found = list.find((item) => item.id === runId)
        if (found) return found
      }
      throw new Error(`no run ${runId}`)
    },
    setJobEnabled: async (id, enabled) => {
      state.requests.push({ call: 'setJobEnabled', id, enabled })
      const list = [...state.jobs, ...state.systemJobs]
      const target = list.find((item) => item.id === id)
      const saved = { ...target, enabled }
      state.jobs = state.jobs.map((item) => (item.id === id ? saved : item))
      state.systemJobs = state.systemJobs.map((item) => (item.id === id ? saved : item))
      return saved
    },
    runJobNow: async (id) => {
      state.requests.push({ call: 'runJobNow', id })
      return { id, runId: 'run-new', status: 'pending' }
    },
    cancelJobRun: async (runId) => {
      state.requests.push({ call: 'cancelJobRun', runId })
      return { ...findRun(state, runId), status: 'cancelled' }
    },
    createJob: async (payload) => {
      state.requests.push({ call: 'createJob', payload })
      const created = jobFrom(payload, 'job-new')
      state.jobs = [...state.jobs, created]
      return created
    },
    updateJob: async (payload) => {
      state.requests.push({ call: 'updateJob', payload })
      const list = [...state.jobs, ...state.systemJobs]
      const current = list.find((item) => item.id === payload.id)
      const saved = jobFrom({ ...current, ...payload }, payload.id)
      state.jobs = state.jobs.map((item) => (item.id === payload.id ? saved : item))
      state.systemJobs = state.systemJobs.map((item) => (item.id === payload.id ? saved : item))
      return saved
    },
    deleteJob: async (id) => {
      state.requests.push({ call: 'deleteJob', id })
      state.jobs = state.jobs.filter((item) => item.id !== id)
      state.systemJobs = state.systemJobs.filter((item) => item.id !== id)
    },
  }
  return backend
}

function findRun(state, runId) {
  for (const list of Object.values(state.runs)) {
    const found = list.find((item) => item.id === runId)
    if (found) return found
  }
  return { id: runId, jobId: 'job-1', status: 'running' }
}

function jobFrom(payload, id) {
  return {
    id,
    name: payload.name ?? id,
    description: payload.description ?? '',
    jobType: payload.job_type ?? 'quotes.finam',
    params: payload.params ?? {},
    scheduleKind: payload.schedule_kind ?? 'cron',
    cronExpr: payload.cron_expr ?? null,
    timezone: payload.timezone ?? 'UTC',
    intervalSeconds: payload.interval_seconds ?? null,
    runAt: payload.run_at ?? null,
    enabled: payload.enabled ?? true,
    isSystem: payload.is_system ?? false,
    systemKey: null,
    owner: null,
    overlapPolicy: payload.overlap_policy ?? 'forbid',
    misfirePolicy: payload.misfire_policy ?? 'skip',
    timeoutSeconds: 3600,
    maxAttempts: 3,
    nextRunAt: '2026-03-11T00:00:00Z',
    lastRunAt: null,
    lastRun: null,
    createdAt: '2026-03-01T00:00:00Z',
    updatedAt: '2026-03-02T00:00:00Z',
  }
}

/**
 * Loads ScheduleSection (and the components it pulls in) with the backend and
 * the toast/confirm dialogs faked, then returns helpers that drive the DOM
 * through React's act().
 */
async function renderSchedule(options) {
  const env = mount()
  const backend = options.backend ?? createBackend(options)
  const toasts = []
  const dialogs = []
  const confirmAnswer = options.confirmAnswer ?? true
  const user = options.user ?? {
    login: 'admin',
    name: 'Admin',
    avatar_url: '',
    role: 'admin',
  }

  const stubs = {
    '@/api/client': {
      apiErrorMessage: (error) =>
        error && typeof error.message === 'string' ? error.message : String(error),
      apiClient: {},
    },
    '@/api/providers': { fetchProviderSettings: backend.fetchProviderSettings },
    '@/api/scheduler': {
      fetchJobs: backend.fetchJobs,
      fetchJobTypes: backend.fetchJobTypes,
      fetchJobRuns: backend.fetchJobRuns,
      fetchRun: backend.fetchRun,
      setJobEnabled: backend.setJobEnabled,
      runJobNow: backend.runJobNow,
      cancelJobRun: backend.cancelJobRun,
      createJob: backend.createJob,
      updateJob: backend.updateJob,
      deleteJob: backend.deleteJob,
    },
    '@/auth/AuthContext': {
      useAuth: () => ({ user, state: 'authenticated', logout: async () => {} }),
    },
    '@/components/ToastHost': {
      toast: (item) => toasts.push(item),
      ToastHost: () => null,
    },
    '@/components/ConfirmHost': {
      confirmDialog: async (dialog) => {
        dialogs.push(dialog)
        return typeof confirmAnswer === 'function' ? confirmAnswer(dialog) : confirmAnswer
      },
      ConfirmHost: () => null,
    },
  }

  const { load } = createLoader()
  const { I18nProvider } = load('i18n/I18nContext.tsx', stubs)
  const { ScheduleSection } = load('components/settings/ScheduleSection.tsx', stubs)
  const { act } = React
  const { createRoot } = require('react-dom/client')
  const root = createRoot(env.container)

  await act(async () => {
    root.render(
      React.createElement(
        I18nProvider,
        null,
        React.createElement(ScheduleSection, options.props ?? {}),
      ),
    )
  })
  // The section loads its data in an effect; one more turn settles it.
  await act(async () => {
    await Promise.resolve()
  })

  const doc = env.document
  const byText = (selector, text) =>
    [...doc.querySelectorAll(selector)].find(
      (node) => (node.textContent ?? '').trim() === text,
    )
  const button = (text) => byText('button', text)

  return {
    env,
    backend,
    toasts,
    dialogs,
    doc,
    root,
    byText,
    button,
    html: () => env.container.innerHTML,
    text: () => env.container.textContent ?? '',
    async click(node) {
      assertNode(node)
      await act(async () => {
        node.dispatchEvent(new env.window.MouseEvent('click', { bubbles: true }))
      })
      await act(async () => {
        await Promise.resolve()
      })
    },
    async type(node, value) {
      assertNode(node)
      const input = node
      const prototype =
        input.tagName === 'SELECT'
          ? env.window.HTMLSelectElement.prototype
          : input.tagName === 'TEXTAREA'
            ? env.window.HTMLTextAreaElement.prototype
            : env.window.HTMLInputElement.prototype
      const setter = Object.getOwnPropertyDescriptor(prototype, 'value').set
      await act(async () => {
        setter.call(input, value)
        input.dispatchEvent(new env.window.Event('input', { bubbles: true }))
        input.dispatchEvent(new env.window.Event('change', { bubbles: true }))
      })
      await act(async () => {
        await Promise.resolve()
      })
    },
    async settle() {
      await act(async () => {
        await Promise.resolve()
      })
      await act(async () => {
        await Promise.resolve()
      })
    },
    async unmount() {
      await act(async () => {
        root.unmount()
      })
      env.restore()
    },
  }
}

function assertNode(node) {
  if (!node) throw new Error('node not found in the rendered view')
}

module.exports = { createBackend, jobFrom, renderSchedule }
