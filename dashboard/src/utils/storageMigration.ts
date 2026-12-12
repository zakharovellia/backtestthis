export const LEGACY_STORAGE_KEYS: Record<string, string> = {
  'th.settings': 'bt.settings',
  'th.locale': 'bt.locale',
  'th.drawings': 'bt.drawings',
  'th.day.noteStore': 'bt.day.noteStore',
  'th.bt.side': 'bt.side',
}

/** Переносит ключи localStorage со старыми именами `th.*` на новые `bt.*` (однократно). */
export function migrateLegacyStorage(storage?: Storage | null): void {
  try {
    const target =
      storage === undefined ? (typeof localStorage === 'undefined' ? null : localStorage) : storage
    if (!target) return
    for (const [legacyKey, nextKey] of Object.entries(LEGACY_STORAGE_KEYS)) {
      const value = target.getItem(legacyKey)
      if (value === null) continue
      if (target.getItem(nextKey) === null) target.setItem(nextKey, value)
      target.removeItem(legacyKey)
    }
  } catch {
    /* localStorage может быть недоступен: приватный режим, запрет хранилища */
  }
}

/* Вызов при импорте: main.tsx подключает модуль раньше остальных, иначе settings.ts и
   drawings.ts успевают прочитать localStorage и закешировать дефолты до переноса. */
migrateLegacyStorage()
