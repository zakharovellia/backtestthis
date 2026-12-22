import { defineConfig, type Plugin } from 'vite'
import react from '@vitejs/plugin-react'
import path from 'path'
import { execSync } from 'child_process'

function gitVersion(): string {
  const fromEnv = process.env.APP_VERSION?.trim()
  if (fromEnv && fromEnv !== 'unknown') {
    return fromEnv
  }
  try {
    return execSync('git rev-parse --short HEAD').toString().trim()
  } catch {
    return 'unknown'
  }
}

function gitCommit(): string {
  const fromEnv = process.env.APP_COMMIT?.trim()
  if (fromEnv) return fromEnv
  try {
    return execSync('git rev-parse --short HEAD').toString().trim()
  } catch {
    return ''
  }
}

function versionManifestPlugin(version: string, commit: string, builtAt: string): Plugin {
  return {
    name: 'version-manifest',
    generateBundle() {
      this.emitFile({
        type: 'asset',
        fileName: 'version.json',
        source: JSON.stringify(
          { version, commit, built_at: builtAt },
          null,
          2,
        ) + '\n',
      })
    },
  }
}

const APP_VERSION = gitVersion()
const APP_COMMIT = gitCommit()
const APP_BUILT_AT = process.env.APP_BUILT_AT?.trim() || new Date().toISOString()

export default defineConfig({
  plugins: [react(), versionManifestPlugin(APP_VERSION, APP_COMMIT, APP_BUILT_AT)],
  define: {
    __APP_VERSION__: JSON.stringify(APP_VERSION),
  },
  resolve: {
    alias: {
      '@': path.resolve(__dirname, './src'),
    },
  },
  server: {
    proxy: {
      '/api': {
        target: process.env.VITE_API_URL || 'https://bt-api.aska.internal',
        changeOrigin: true,
        secure: false,
      },
      '/health': {
        target: process.env.VITE_API_URL || 'https://bt-api.aska.internal',
        changeOrigin: true,
        secure: false,
      },
    },
  },
  build: {
    outDir: 'dist',
  },
})
