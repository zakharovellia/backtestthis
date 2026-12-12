import { Fragment } from 'react'
import { ChevronDownIcon, RefreshIcon } from '@/components/Icons'
import { useI18n } from '@/i18n/I18nContext'
import { useAccounts } from '@/settings/AccountsContext'
import { accountsView, providerInitial } from '@/settings/accounts'
import { useSettings } from '@/settings/SettingsContext'
import '@/styles/settings-shell.css'

export interface AccountPillProps {
  onOpen: () => void
}

export function AccountPill({ onOpen }: AccountPillProps) {
  const { t } = useI18n()
  const { settings } = useSettings()
  const { accounts, loading, error, reload } = useAccounts()
  const state = accountsView({ accounts, loading, error }, settings.conn)

  return (
    <div className="account-pill">
      <button
        type="button"
        id="accountPill"
        className="acc-main"
        title={t('menu.account')}
        aria-label={t('menu.account')}
        aria-haspopup="dialog"
        onClick={onOpen}
      >
        {state.status === 'loading' ? (
          <span className="acc-txt">
            <b>{t('acc.loading')}</b>
          </span>
        ) : state.status === 'error' ? (
          <span className="acc-txt">
            <b>{t('acc.error')}</b>
          </span>
        ) : state.views.length === 0 ? (
          <span className="acc-txt">
            <b>{t('acc.empty')}</b>
          </span>
        ) : (
          state.views.map((view, index) => (
            <Fragment key={view.id}>
              {index > 0 ? <span className="acc-div" aria-hidden="true" /> : null}
              <span className="acc-seg">
                <span
                  className={`ex-ava${view.exchange ? ` ${view.exchange}` : ''}`}
                  aria-hidden="true"
                >
                  {providerInitial(view.provider)}
                  {view.connected === null ? null : (
                    <i className={`st${view.connected ? '' : ' off'}`} />
                  )}
                </span>
                <span className="acc-txt">
                  <b>{view.label}</b>
                  <small>{view.currency}</small>
                </span>
              </span>
            </Fragment>
          ))
        )}
        <span className="acc-chev" aria-hidden="true">
          <ChevronDownIcon size={12} />
        </span>
      </button>
      {state.status === 'error' ? (
        <>
          <span className="acc-error-msg" title={state.message}>
            <small>{state.message}</small>
          </span>
          <button
            type="button"
            className="btn sm acc-retry"
            onClick={() => void reload()}
          >
            <RefreshIcon size={12} />
            {t('acc.retry')}
          </button>
        </>
      ) : null}
    </div>
  )
}
