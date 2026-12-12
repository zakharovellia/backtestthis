import { apiClient } from './client'
import {
  parseInstrumentTemplate,
  parseInstrumentTemplates,
  type InstrumentTemplate,
  type TemplateInstrument,
} from '@/components/templates/templateModel'

export type { InstrumentTemplate, TemplateInstrument } from '@/components/templates/templateModel'

export interface TemplatePatch {
  name?: string
  instruments?: TemplateInstrument[]
}

export async function fetchInstrumentTemplates(): Promise<InstrumentTemplate[]> {
  const { data } = await apiClient.get<unknown>('/api/FetchInstrumentTemplates')
  return parseInstrumentTemplates(data)
}

export async function createInstrumentTemplate(
  name: string,
  instruments: TemplateInstrument[],
): Promise<InstrumentTemplate> {
  const { data } = await apiClient.post<unknown>('/api/CreateInstrumentTemplate', {
    name,
    instruments,
  })
  const template = parseInstrumentTemplate(data)
  if (!template) throw new Error('malformed template payload')
  return template
}

export async function updateInstrumentTemplate(
  id: string,
  patch: TemplatePatch,
): Promise<InstrumentTemplate> {
  const body: Record<string, unknown> = { id }
  if (patch.name !== undefined) body.name = patch.name
  if (patch.instruments !== undefined) body.instruments = patch.instruments
  const { data } = await apiClient.put<unknown>('/api/UpdateInstrumentTemplate', body)
  const template = parseInstrumentTemplate(data)
  if (!template) throw new Error('malformed template payload')
  return template
}

export async function deleteInstrumentTemplate(id: string): Promise<void> {
  await apiClient.post('/api/DeleteInstrumentTemplate', { id })
}
