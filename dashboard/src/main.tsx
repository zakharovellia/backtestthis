import './utils/storageMigration'
import React from 'react'
import ReactDOM from 'react-dom/client'
import { BrowserRouter } from 'react-router-dom'
import App from './App'
import { AuthProvider } from './auth/AuthContext'
import { I18nProvider } from './i18n/I18nContext'
import { AccountsProvider } from './settings/AccountsContext'
import { SettingsProvider } from './settings/SettingsContext'
import './styles/globals.css'

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <I18nProvider>
      <SettingsProvider>
        <BrowserRouter>
          <AuthProvider>
            <AccountsProvider>
              <App />
            </AccountsProvider>
          </AuthProvider>
        </BrowserRouter>
      </SettingsProvider>
    </I18nProvider>
  </React.StrictMode>,
)
