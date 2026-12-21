import {
  useCallback,
  useEffect,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
} from 'react'
import {
  createSessionNote,
  deleteSessionNote,
  updateSessionNote,
  type SessionNote,
} from '@/api/sessionNotes'
import { CheckIcon, ClockIcon, NoteIcon } from '@/components/Icons'
import { useI18n } from '@/i18n/I18nContext'
import type { TranslationKey } from '@/i18n/translations'
import { formatShortDate } from './dayData'
import {
  AUTOSAVE_DELAY_MS,
  JOURNAL_PAGE,
  NOTE_RATING_MAX,
  NOTE_STORE_KEY,
  addTag,
  draftSignature,
  filterNotes,
  hasDraftContent,
  migrateNoteStore,
  noteAuthors,
  noteTags,
  serializeNoteStore,
  tagOptions,
  toggleTag,
  withNoteRatings,
  type NoteDraft,
  type NoteRating,
  type NoteRatingMap,
} from './notesData'

interface NotesPanelProps {
  symbol: string
  dateKey: string
  author: string
  notes: SessionNote[]
  loading: boolean
  error: boolean
  onChanged: () => void
  onOpenDate: (isoDate: string) => void
}

const EMPTY_EDITOR: NoteDraft = { id: null, text: '', tags: [], rating: 0 }

const STARS = [1, 2, 3, 4, 5] as const

const STAR_PATH =
  'M12 3.6l2.6 5.3 5.8.8-4.2 4.1 1 5.8-5.2-2.7-5.2 2.7 1-5.8L3.6 9.7l5.8-.8L12 3.6z'

function readRatingStore(): NoteRatingMap {
  if (typeof window === 'undefined') return {}
  try {
    return migrateNoteStore(window.localStorage.getItem(NOTE_STORE_KEY))
  } catch {
    return {}
  }
}

function writeRatingStore(ratings: NoteRatingMap): void {
  if (typeof window === 'undefined') return
  try {
    window.localStorage.setItem(NOTE_STORE_KEY, serializeNoteStore(ratings))
  } catch {
    // Private mode or a full quota: the note itself still saves through the API.
  }
}

export function NotesPanel({
  symbol,
  dateKey,
  author,
  notes,
  loading,
  error,
  onChanged,
  onOpenDate,
}: NotesPanelProps) {
  const { t, locale } = useI18n()
  const [editor, setEditor] = useState<NoteDraft>(EMPTY_EDITOR)
  const [customTag, setCustomTag] = useState('')
  const [saving, setSaving] = useState(false)
  const [savedAt, setSavedAt] = useState<Date | null>(null)
  const [saveTick, setSaveTick] = useState(0)
  const [saveError, setSaveError] = useState<string | null>(null)
  const [confirmId, setConfirmId] = useState<string | null>(null)
  const [authorFilter, setAuthorFilter] = useState('')
  const [tagFilter, setTagFilter] = useState('')
  const [showAll, setShowAll] = useState(false)
  const [ratingCache, setRatingCache] = useState<NoteRatingMap>(readRatingStore)
  const ratingCacheRef = useRef<NoteRatingMap>(ratingCache)
  const latest = useRef({ symbol, dateKey, author, onChanged, t })
  const lastSavedSignature = useRef('')
  const inFlight = useRef(false)
  const pendingRetry = useRef(false)
  const draftToken = useRef(0)
  const starRefs = useRef<Array<HTMLButtonElement | null>>([])

  useEffect(() => {
    latest.current = { symbol, dateKey, author, onChanged, t }
  })

  useEffect(() => {
    setAuthorFilter('')
    setTagFilter('')
    setShowAll(false)
  }, [symbol])

  useEffect(() => {
    draftToken.current += 1
    setEditor(EMPTY_EDITOR)
    setCustomTag('')
    setSaveError(null)
    setSavedAt(null)
    setConfirmId(null)
    lastSavedSignature.current = ''
  }, [symbol, dateKey])

  const rememberRating = (id: string, rating: NoteRating) => {
    const next: NoteRatingMap = { ...ratingCacheRef.current }
    if (rating > 0) next[id] = rating
    else delete next[id]
    ratingCacheRef.current = next
    setRatingCache(next)
    writeRatingStore(next)
  }

  const forgetRating = (id: string) => {
    if (!(id in ratingCacheRef.current)) return
    const next: NoteRatingMap = { ...ratingCacheRef.current }
    delete next[id]
    ratingCacheRef.current = next
    setRatingCache(next)
    writeRatingStore(next)
  }

  const rated = useMemo(() => withNoteRatings(notes, ratingCache), [notes, ratingCache])
  const ratingById = useMemo(
    () => new Map(rated.map((note) => [note.id, note.rating])),
    [rated],
  )
  const options = useMemo(() => tagOptions(notes, editor.tags), [notes, editor.tags])
  const authors = useMemo(() => noteAuthors(notes), [notes])
  const tags = useMemo(() => noteTags(notes), [notes])

  useEffect(() => {
    if (!loading && authorFilter && !authors.includes(authorFilter)) setAuthorFilter('')
  }, [loading, authorFilter, authors])

  useEffect(() => {
    if (!loading && tagFilter && !tags.includes(tagFilter)) setTagFilter('')
  }, [loading, tagFilter, tags])
  const filtered = useMemo(
    () => filterNotes(rated, { author: authorFilter, tag: tagFilter }),
    [rated, authorFilter, tagFilter],
  )
  const visible = showAll ? filtered : filtered.slice(0, JOURNAL_PAGE)
  const timeFormat = useMemo(
    () => new Intl.DateTimeFormat(locale, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }),
    [locale],
  )
  const currentYear = new Date().getUTCFullYear()

  const persist = useCallback(async (draft: NoteDraft) => {
    const { symbol: activeSymbol, dateKey: activeDate, author: activeAuthor } = latest.current
    const text = draft.text.trim()
    if (!text) return
    if (inFlight.current) {
      pendingRetry.current = true
      return
    }
    const signature = draftSignature({ ...draft, text })
    if (draft.id && signature === lastSavedSignature.current) return
    inFlight.current = true
    pendingRetry.current = false
    const token = draftToken.current
    setSaving(true)
    setSaveError(null)
    let saved = false
    try {
      const payload = { note_text: text, tags: draft.tags, rating: draft.rating }
      const note = draft.id
        ? await updateSessionNote({ id: draft.id, ...payload })
        : await createSessionNote({
            note_date: activeDate,
            symbol: activeSymbol,
            author: activeAuthor,
            ...payload,
          })
      const stillEditing = draftToken.current === token
      if (stillEditing) {
        lastSavedSignature.current = draftSignature({
          id: note.id,
          text,
          tags: draft.tags,
          rating: draft.rating,
        })
        setEditor((current) => (current.id ? current : { ...current, id: note.id }))
        setSavedAt(new Date())
      }
      rememberRating(note.id, draft.rating)
      saved = stillEditing
      latest.current.onChanged()
    } catch {
      if (draftToken.current === token) setSaveError(latest.current.t('day.notes.saveError'))
    } finally {
      inFlight.current = false
      setSaving(false)
      if (saved || pendingRetry.current) {
        pendingRetry.current = false
        setSaveTick((value) => value + 1)
      }
    }
    // Latest props live in a ref so a parent re-render cannot restart the debounce timer.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  useEffect(() => {
    if (!editor.text.trim()) return
    if (draftSignature(editor) === lastSavedSignature.current) return
    const timer = window.setTimeout(() => {
      void persist(editor)
    }, AUTOSAVE_DELAY_MS)
    return () => window.clearTimeout(timer)
  }, [editor, persist, saveTick])

  const remove = async (id: string) => {
    setSaveError(null)
    try {
      await deleteSessionNote(id)
      setEditor((current) => {
        if (current.id !== id) return current
        draftToken.current += 1
        lastSavedSignature.current = ''
        return EMPTY_EDITOR
      })
      forgetRating(id)
      setConfirmId((current) => (current === id ? null : current))
      onChanged()
    } catch {
      setSaveError(t('day.notes.saveError'))
    }
  }

  const commitCustomTag = () => {
    if (!customTag.trim()) return
    setEditor((current) => ({ ...current, tags: addTag(current.tags, customTag) }))
    setCustomTag('')
  }

  const selectRating = (value: NoteRating) => {
    setEditor((current) => ({ ...current, rating: current.rating === value ? 0 : value }))
  }

  const onStarKeyDown = (event: ReactKeyboardEvent<HTMLButtonElement>, value: NoteRating) => {
    let target: number | null = null
    if (event.key === 'ArrowRight' || event.key === 'ArrowUp') {
      target = Math.min(NOTE_RATING_MAX, value + 1)
    } else if (event.key === 'ArrowLeft' || event.key === 'ArrowDown') {
      target = Math.max(1, value - 1)
    } else if (event.key === 'Home') {
      target = 1
    } else if (event.key === 'End') {
      target = NOTE_RATING_MAX
    } else if (event.key === '0' || event.key === 'Backspace' || event.key === 'Delete') {
      event.preventDefault()
      setEditor((current) => ({ ...current, rating: 0 }))
      return
    } else {
      return
    }
    event.preventDefault()
    const rating = target as NoteRating
    setEditor((current) => ({ ...current, rating }))
    starRefs.current[rating - 1]?.focus()
  }

  const clearEditor = () => {
    draftToken.current += 1
    setEditor(EMPTY_EDITOR)
    lastSavedSignature.current = ''
    setSaveError(null)
  }

  const startEdit = (note: SessionNote) => {
    draftToken.current += 1
    const rating = ratingById.get(note.id) ?? 0
    const draft: NoteDraft = { id: note.id, text: note.note_text, tags: [...note.tags], rating }
    setEditor(draft)
    lastSavedSignature.current = draftSignature(draft)
    setSavedAt(null)
    setSaveError(null)
  }

  const dirty = Boolean(editor.text.trim()) && draftSignature(editor) !== lastSavedSignature.current

  const status = saving ? (
    <>
      <ClockIcon size={12} /> {t('day.notes.saving')}
    </>
  ) : dirty || !savedAt ? (
    <>
      <NoteIcon size={12} /> {t('day.notes.autosave' as TranslationKey)}
    </>
  ) : (
    <>
      <CheckIcon size={12} strokeWidth={2.4} />{' '}
      {t('day.notes.savedShort' as TranslationKey, { time: timeFormat.format(savedAt) })}
    </>
  )

  return (
    <>
      <section className="insp-sec" aria-label={t('day.notes.title')}>
        <div className="sec-title">{t('day.notes.title')}</div>
        <div className="chips">
          {options.map((tag) => (
            <button
              key={tag}
              type="button"
              className={`chip${editor.tags.includes(tag) ? ' on' : ''}`}
              aria-pressed={editor.tags.includes(tag)}
              onClick={() => setEditor((current) => ({ ...current, tags: toggleTag(current.tags, tag) }))}
            >
              {tag}
            </button>
          ))}
          <input
            className="chip chip-input"
            value={customTag}
            placeholder={t('day.notes.addTag')}
            aria-label={t('day.notes.tags')}
            maxLength={64}
            spellCheck={false}
            onChange={(event) => setCustomTag(event.target.value)}
            onBlur={commitCustomTag}
            onKeyDown={(event) => {
              if (event.key === 'Enter') {
                event.preventDefault()
                commitCustomTag()
              }
            }}
          />
        </div>
        <div
          style={{
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            gap: 8,
            margin: '12px 0 6px',
          }}
        >
          <span className="field-label">{t('day.rating.label' as TranslationKey)}</span>
          <div
            role="radiogroup"
            aria-label={t('day.rating.aria' as TranslationKey, { rating: editor.rating })}
            aria-orientation="horizontal"
            style={{ display: 'inline-flex', alignItems: 'center', gap: 1 }}
          >
            {STARS.map((value) => {
              const on = value <= editor.rating
              const selected = editor.rating === value
              return (
                <button
                  key={value}
                  ref={(node) => {
                    starRefs.current[value - 1] = node
                  }}
                  type="button"
                  role="radio"
                  aria-checked={selected}
                  aria-label={t('day.rating.star' as TranslationKey, { value })}
                  title={
                    selected
                      ? t('day.rating.clear' as TranslationKey)
                      : t('day.rating.star' as TranslationKey, { value })
                  }
                  tabIndex={selected || (editor.rating === 0 && value === 1) ? 0 : -1}
                  onClick={() => selectRating(value)}
                  onKeyDown={(event) => onStarKeyDown(event, value)}
                  style={{
                    display: 'grid',
                    placeItems: 'center',
                    width: 24,
                    height: 24,
                    padding: 2,
                    border: 0,
                    background: 'transparent',
                    color: on ? 'var(--yellow)' : 'var(--label-3)',
                    transition: 'color 0.15s ease',
                  }}
                >
                  <svg
                    width={17}
                    height={17}
                    viewBox="0 0 24 24"
                    aria-hidden="true"
                    fill={on ? 'currentColor' : 'none'}
                    stroke="currentColor"
                    strokeWidth={1.7}
                    strokeLinejoin="round"
                  >
                    <path d={STAR_PATH} />
                  </svg>
                </button>
              )
            })}
          </div>
        </div>
        <textarea
          className="textarea"
          value={editor.text}
          placeholder={t('day.notes.textPlaceholder')}
          aria-label={t('day.notes.text')}
          title={t('day.notes.autosaveHint' as TranslationKey)}
          onChange={(event) => setEditor((current) => ({ ...current, text: event.target.value }))}
          onKeyDown={(event) => {
            if ((event.metaKey || event.ctrlKey) && event.key === 'Enter') {
              event.preventDefault()
              void persist(editor)
            }
          }}
        />
        <div className="note-status">
          <span
            className="note-status-text"
            aria-live="polite"
            title={t('day.notes.autosaveHint' as TranslationKey)}
          >
            {status}
          </span>
          {hasDraftContent(editor) ? (
            <button type="button" className="btn sm plain" onClick={clearEditor}>
              {t('day.notes.cancel')}
            </button>
          ) : null}
        </div>
        {saveError ? <div className="notes-error">{saveError}</div> : null}
      </section>

      <section className="insp-sec">
        <div className="sec-title">
          {t('day.notes.journal', { symbol })}
          <span className="r faint">{filtered.length ? filtered.length : ''}</span>
        </div>
        {notes.length ? (
          <div className="journal-filters">
            <select
              className="select"
              value={authorFilter}
              aria-label={t('day.notes.author')}
              onChange={(event) => setAuthorFilter(event.target.value)}
            >
              <option value="">{t('day.notes.allAuthors')}</option>
              {authors.map((value) => (
                <option key={value} value={value}>
                  {value}
                </option>
              ))}
            </select>
            <select
              className="select"
              value={tagFilter}
              aria-label={t('day.notes.tags')}
              onChange={(event) => setTagFilter(event.target.value)}
            >
              <option value="">{t('day.notes.allTags')}</option>
              {tags.map((value) => (
                <option key={value} value={value}>
                  {value}
                </option>
              ))}
            </select>
          </div>
        ) : null}
        {loading && !notes.length ? <div className="empty-note">{t('day.loading')}</div> : null}
        {error ? <div className="notes-error">{t('day.notes.error')}</div> : null}
        {!loading && !error && !notes.length ? (
          <div className="empty-note">{t('day.notes.journalEmpty')}</div>
        ) : null}
        {notes.length && !filtered.length ? (
          <div className="empty-note">{t('day.notes.filtered')}</div>
        ) : null}
        <div className="note-list">
          {visible.map((note) => {
            const current = note.note_date === dateKey
            const own = note.author === author
            const rating = ratingById.get(note.id) ?? 0
            const date = formatShortDate(
              note.note_date,
              locale,
              Number(note.note_date.slice(0, 4)) !== currentYear,
            )
            const body = (
              <>
                <div className="top">
                  <span>{date}</span>
                  <span className="faint">
                    {rating ? (
                      <span
                        style={{ color: 'var(--yellow)', marginRight: 6, letterSpacing: '1px' }}
                        title={t('day.rating.aria' as TranslationKey, { rating })}
                      >
                        {'★'.repeat(rating)}
                      </span>
                    ) : null}
                    {note.author}
                  </span>
                </div>
                <div className="txt">
                  {note.tags.length ? <span className="faint">{note.tags.join(' · ')} </span> : null}
                  {note.note_text}
                </div>
              </>
            )
            if (!current) {
              return (
                <button
                  key={note.id}
                  type="button"
                  className="note-item"
                  onClick={() => onOpenDate(note.note_date)}
                >
                  {body}
                </button>
              )
            }
            return (
              <div key={note.id} className="note-item cur">
                {body}
                {own ? (
                  <div className="note-actions">
                    {confirmId === note.id ? (
                      <>
                        <span className="note-confirm">{t('day.notes.deleteConfirm')}</span>
                        <button
                          type="button"
                          className="btn sm is-danger"
                          onClick={() => void remove(note.id)}
                        >
                          {t('day.notes.deleteYes')}
                        </button>
                        <button type="button" className="btn sm plain" onClick={() => setConfirmId(null)}>
                          {t('day.notes.cancel')}
                        </button>
                      </>
                    ) : (
                      <>
                        <button type="button" className="btn sm plain" onClick={() => startEdit(note)}>
                          {t('day.notes.edit')}
                        </button>
                        <button
                          type="button"
                          className="btn sm plain"
                          onClick={() => setConfirmId(note.id)}
                        >
                          {t('day.notes.delete')}
                        </button>
                      </>
                    )}
                  </div>
                ) : null}
              </div>
            )
          })}
        </div>
        {!showAll && filtered.length > JOURNAL_PAGE ? (
          <button type="button" className="btn sm plain journal-more" onClick={() => setShowAll(true)}>
            {t('day.notes.showAll', { count: filtered.length })}
          </button>
        ) : null}
      </section>
    </>
  )
}