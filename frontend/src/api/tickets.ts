import { apiClient } from './client'
import type { BasePaginationResponse } from '@/types'

const clientIDPattern = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/i

export function newClientID(): string {
  const cryptoObj = globalThis.crypto
  if (typeof cryptoObj?.randomUUID === 'function') return cryptoObj.randomUUID()
  const bytes = new Uint8Array(16)
  if (typeof cryptoObj?.getRandomValues === 'function') cryptoObj.getRandomValues(bytes)
  else for (let i = 0; i < bytes.length; i += 1) bytes[i] = Math.floor(Math.random() * 256)
  bytes[6] = (bytes[6] & 0x0f) | 0x40
  bytes[8] = (bytes[8] & 0x3f) | 0x80
  const hex = Array.from(bytes, (byte) => byte.toString(16).padStart(2, '0')).join('')
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
}

export function isClientID(value: string): boolean {
  return clientIDPattern.test(value)
}

export const ticketStatuses = ['open', 'in_progress', 'waiting_user', 'resolved', 'closed'] as const
export const ticketCategories = ['billing', 'api', 'account', 'other'] as const
export const ticketPriorities = ['normal', 'high', 'urgent'] as const
export const TICKET_IMAGE_MAX_BYTES = 5 * 1024 * 1024
export const TICKET_IMAGE_MAX_COUNT = 4
export const TICKET_IMAGE_MIME_TYPES = ['image/png', 'image/jpeg', 'image/webp', 'image/gif'] as const
export const TICKET_IMAGE_ACCEPT = TICKET_IMAGE_MIME_TYPES.join(',')
export type TicketStatus = typeof ticketStatuses[number]
export type TicketCategory = typeof ticketCategories[number]
export type TicketPriority = typeof ticketPriorities[number]
export type AdminTicketScope = 'main' | 'subsite' | 'all'

export function isSupportedTicketImageType(type: string): boolean {
  const normalized = type.trim().toLowerCase()
  return normalized === 'image/jpg' || (TICKET_IMAGE_MIME_TYPES as readonly string[]).includes(normalized)
}

export interface TicketAttachment {
  id: number
  ticket_id?: number
  message_id?: number
  file_name: string
  content_type: string
  size_bytes: number
  width: number
  height: number
  created_at: string
}

export interface Ticket {
  id: number
  user_id: number
  subsite_id?: number | null
  subsite_name?: string
  subsite_domain?: string
  subject: string
  contact: string
  category: TicketCategory
  priority: TicketPriority
  status: TicketStatus
  assignee_id: number | null
  assignee_name: string
  user_name: string
  user_email?: string
  created_at: string
  updated_at: string
  last_message_at: string
  last_message_preview: string
  last_message_id: number
  unread_count: number
}

export interface TicketMessage {
  id: number
  ticket_id: number
  author_id: number | null
  author_role: 'user' | 'admin' | 'system'
  author_name: string
  content: string
  kind: 'reply' | 'event'
  event_type?: string
  event_data?: { from?: unknown; to?: unknown; has_attachments?: boolean; image_only?: boolean }
  attachments?: TicketAttachment[]
  created_at: string
}

export interface TicketDetail {
  ticket: Ticket
  messages: TicketMessage[]
  has_more: boolean
  requester?: {
    id: number
    username: string
    email: string
    balance: number
    status: string
    created_at: string
    today_tokens?: number
    today_cost?: number
    recharged_14d?: number
    usage_stats_available?: boolean
    recharge_stats_available?: boolean
  }
}

export type TicketStats = Record<TicketStatus | 'total' | 'unread', number> & {
  can_create?: boolean
  next_create_at?: string | null
  daily_limit?: number
  today_created?: number
  min_create_balance?: number
  current_balance?: number
  balance_insufficient?: boolean
}
export interface TicketFilters {
  page: number
  page_size: number
  search?: string
  status?: TicketStatus | 'active' | 'unread' | ''
  category?: TicketCategory | ''
  priority?: TicketPriority | ''
  assigned_to?: 'all' | 'mine' | 'unassigned'
  scope?: AdminTicketScope
  subsite_id?: number
}
export interface TicketStatsParams {
  scope?: AdminTicketScope
  subsite_id?: number
}
export interface CreateTicket {
  subject: string
  contact: string
  content: string
  category: TicketCategory
  priority: TicketPriority
  client_id: string
  attachment_ids?: number[]
}
export interface TicketReply {
  content: string
  client_id: string
  status?: 'waiting_user' | 'resolved' | 'in_progress'
  attachment_ids?: number[]
}
export interface TicketUpdate {
  status?: TicketStatus
  priority?: TicketPriority
  assigned_to?: 'me' | 'unassigned'
}
export interface ProactiveTicketInput {
  user_id: number
  subject?: string
  content: string
  attachment_ids?: number[]
}
export interface TicketRecallResult {
  detail: TicketDetail
  deleted_message_id: number
  email_cancelled: boolean
}

export function ticketsAPI(admin: boolean) {
  const base = admin ? '/admin/tickets' : '/tickets'
  return {
    async list(params: TicketFilters, signal?: AbortSignal) {
      return (await apiClient.get<BasePaginationResponse<Ticket>>(base, { params, signal })).data
    },
    async stats(signal?: AbortSignal, params?: TicketStatsParams) {
      return (await apiClient.get<TicketStats>(`${base}/stats`, { params, signal })).data
    },
    async detail(id: number, signal?: AbortSignal, before_id?: number) {
      return (await apiClient.get<TicketDetail>(`${base}/${id}`, { params: { before_id }, signal })).data
    },
    async create(input: CreateTicket) {
      return (await apiClient.post<TicketDetail>('/tickets', input)).data
    },
    async proactiveCreate(input: ProactiveTicketInput) {
      return (await apiClient.post<TicketDetail>('/admin/tickets', input)).data
    },
    async reply(id: number, input: TicketReply) {
      return (await apiClient.post<TicketDetail>(`${base}/${id}/replies`, input)).data
    },
    async recallMessage(ticketID: number, messageID: number) {
      return (await apiClient.delete<TicketRecallResult>(`/admin/tickets/${ticketID}/messages/${messageID}`)).data
    },
    async update(id: number, input: TicketUpdate) {
      return (await apiClient.patch<TicketDetail>(`${base}/${id}`, input)).data
    },
    async read(id: number, last_message_id: number) {
      await apiClient.post(`${base}/${id}/read`, { last_message_id })
    },
    async uploadAttachment(file: File, signal?: AbortSignal) {
      const form = new FormData()
      form.append('file', file)
      return (await apiClient.post<TicketAttachment>(`${base}/attachments`, form, {
        headers: { 'Content-Type': 'multipart/form-data' },
        signal
      })).data
    },
    async deletePendingAttachment(attachmentID: number) {
      await apiClient.delete(`${base}/attachments/${attachmentID}`)
    },
    async fetchAttachmentBlob(ticketID: number, attachmentID: number, signal?: AbortSignal) {
      return (await apiClient.get<Blob>(`${base}/${ticketID}/attachments/${attachmentID}`, {
        responseType: 'blob',
        signal
      })).data
    }
  }
}
