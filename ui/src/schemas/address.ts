import { z } from 'zod'
import { nonEmpty, optionalString, positiveInt } from '@go-tangra/ui/forms'

export const ADDRESS_STATUSES = ['active', 'reserved', 'dhcp', 'deprecated', 'offline'] as const
export const ADDRESS_TYPES = ['host', 'gateway', 'broadcast', 'network', 'virtual', 'anycast'] as const

/** RFC 1123 host name label(s). */
export const hostname = z.string().trim().max(253).regex(/^(?=.{1,253}$)([a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)(\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$/i, 'Use a valid host name.')

const count = positiveInt.pipe(z.number().int().min(1, 'At least 1.').max(1024, 'At most 1024.')).meta({ kind: 'number' })

/** Next-free allocation (POST /ip-addresses/allocate). */
export const allocateSchema = z.object({
  subnet_id: nonEmpty(64),
  hostname: optionalString(253).pipe(hostname.optional()),
})
/** Bulk allocation (POST /ip-addresses/bulk-allocate). */
export const bulkAllocateSchema = z.object({
  subnet_id: nonEmpty(64),
  count,
  hostname_prefix: optionalString(60).pipe(z.string().regex(/^[a-z0-9-]+$/i, 'Letters, digits and dashes only.').optional()),
})
/** A picked or typed address (POST /ip-addresses). */
export const createAddressSchema = z.object({
  subnet_id: nonEmpty(64),
  address: z.string().trim().min(1, 'Pick or enter an address.').pipe(z.union([z.ipv4(), z.ipv6()], 'Use a valid IP address.')),
  hostname: optionalString(253).pipe(hostname.optional()),
  status: z.enum(ADDRESS_STATUSES),
  device_id: optionalString(64),
  mac_address: optionalString(17).pipe(z.string().regex(/^([0-9a-f]{2}([:-][0-9a-f]{2}){5}|[0-9a-f]{4}(\.[0-9a-f]{4}){2}|[0-9a-f]{12})$/i, 'Use a valid MAC address.').optional()),
  description: optionalString(1024),
})

export const REPORT_STATES = ['reported', 'not_reported'] as const

export const addressFilterSchema = z.object({
  subnet_id: z.string().optional(),
  status: z.enum(ADDRESS_STATUSES).optional(),
  address_type: z.enum(ADDRESS_TYPES).optional(),
  hostname: z.string().trim().max(253).optional(),
  report_state: z.enum(REPORT_STATES).optional(),
  conflict: z.boolean().optional(),
  // 022: full or partial MAC in any notation (the server strips : - . and spaces).
  mac: z
    .string()
    .trim()
    .max(64)
    .refine((v) => v === '' || /^[0-9A-Fa-f]{2,12}$/.test(v.replace(/[:.\s-]/g, '')), '2 to 12 hex digits (separators : - . allowed)')
    .optional(),
})
