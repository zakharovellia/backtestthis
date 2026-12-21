/** Читает строку из localStorage; '' если ключа нет или хранилище недоступно. */
export function readStoredString(key: string): string {
  try {
    if (typeof localStorage === 'undefined') return ''
    return localStorage.getItem(key) ?? ''
  } catch {
    return ''
  }
}

/** Пишет строку в localStorage, молча игнорируя недоступное хранилище. */
export function writeStoredString(key: string, value: string): void {
  try {
    if (typeof localStorage === 'undefined') return
    localStorage.setItem(key, value)
  } catch {
    /* localStorage может быть недоступен: приватный режим, запрет хранилища */
  }
}
