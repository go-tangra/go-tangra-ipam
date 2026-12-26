<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
import { UiPage, UiAlert, UiCard, UiForm, UiInput, UiSelect, UiNumberInput, UiButton, UiDataTable, UiStatusChip, UiBadge, UiLiveIndicator, UiDrawer, UiTooltip, useConfirm, useListQuery, type Column, type SelectOption } from '@go-tangra/ui'
import { useZodForm } from '@go-tangra/ui/forms'
import { ADDRESS_LIST, useAddresses, type AddressFilter } from '@/stores/addresses'
import { useSubnets } from '@/stores/subnets'
import { useLive } from '@/stores/live'
import { addressFilterSchema, allocateSchema, bulkAllocateSchema, ADDRESS_STATUSES, ADDRESS_TYPES } from '@/schemas'
import { useHostSync } from '@/stores/hostsync'
import { useDevices } from '@/stores/devices'
import AddressPicker from './picker.vue'
import { addressLinkText, addressLinkTitle, macSourceLabel, macSourceText } from './mac'
import { useAbility } from '@casl/vue'
import type { IPAddress, PingResult } from '@/api/types'
import { describe } from '@/api/client'

const store = useAddresses()
const subnets = useSubnets()
const live = useLive()
const confirm = useConfirm()
const hostSync = useHostSync()
const ability = useAbility()
const canClear = computed(() => ability.can('clear', 'AddressConflict'))
const canCreate = computed(() => ability.can('create', 'IpAddress'))
const reportOptions: SelectOption[] = [{ title: 'reported', value: 'reported' }, { title: 'no longer reported', value: 'not_reported' }, { title: 'in conflict', value: 'conflict' }]
const reportFilter = ref<string | undefined>(undefined)
const statusOptions: SelectOption[] = ADDRESS_STATUSES.map((s) => ({ title: s, value: s }))
const typeOptions: SelectOption[] = ADDRESS_TYPES.map((s) => ({ title: s, value: s }))
const subnetOptions = computed<SelectOption[]>(() => subnets.all.map((s) => ({ title: s.name + ' (' + s.cidr + ')', value: s.id })))

let release: (() => void) | null = null
// Names of the devices that reported ARP-learned MACs (feature 022).
const devices = useDevices()
const deviceNames = ref<Record<string, string>>({})
const deviceOptions = computed<SelectOption[]>(() => Object.entries(deviceNames.value).map(([value, title]) => ({ title, value })))
const deviceName = (id: string): string => deviceNames.value[id] ?? ''
const macColors = { ARP: 'info', Agent: 'success', Manual: 'neutral' } as const
async function loadDeviceNames(): Promise<void> {
  try {
    deviceNames.value = Object.fromEntries((await devices.lookup()).map((d) => [d.id, d.name]))
  } catch {
    // names are a convenience: the tooltip falls back to the id
  }
}
// --- server paging and sorting (page / size / sort in the URL: ?addresses.page=…) ---
const lq = useListQuery('addresses', ADDRESS_LIST)
let filterValue: AddressFilter = {}
async function load(): Promise<void> {
  const res = await store.list(filterValue, lq.query.value)
  if (res?.page) lq.clampTo(res.page) // a page beyond the end answers the last page
}
watch(lq.query, () => void load())

onMounted(() => {
  void load()
  void subnets.loadAll()
  void loadDeviceNames()
  release = live.connect()
})
onUnmounted(() => release?.())

/** Filters changed: back to page 1 (which reloads), or reload in place. */
const filter = useZodForm(addressFilterSchema, {
  initial: { hostname: '', mac: '' },
  onSubmit: (f) => {
    const next: AddressFilter = {
      subnet_id: f.subnet_id || undefined, status: f.status, address_type: f.address_type, hostname: f.hostname || undefined, mac: f.mac || undefined,
      report_state: reportFilter.value === 'conflict' ? undefined : reportFilter.value, conflict: reportFilter.value === 'conflict' ? true : undefined,
    }
    const changed = JSON.stringify(next) !== JSON.stringify(filterValue)
    filterValue = next
    if (changed && lq.page.value !== 1) lq.resetPage()
    else return load()
  },
})
const reload = () => void filter.submit()

// --- pick a checked address (picker.vue) ---
const picker = ref(false)
const pickerSubnet = ref<string | undefined>(undefined)
function openPicker(): void {
  pickerSubnet.value = (filter.values.subnet_id as string | undefined) || undefined
  picker.value = true
}

// --- allocate / bulk dialogs: one schema each ---
type Mode = 'single' | 'bulk'
const mode = ref<Mode | null>(null)
const actionError = ref('')
const single = useZodForm(allocateSchema, { onSubmit: (v) => store.allocate({ subnet_id: v.subnet_id, hostname: v.hostname }), onSuccess: () => (mode.value = null) })
const bulk = useZodForm(bulkAllocateSchema, { onSubmit: (v) => store.bulkAllocate({ subnet_id: v.subnet_id, count: v.count, hostname_prefix: v.hostname_prefix }), onSuccess: () => (mode.value = null) })
const forms = { single, bulk }
const current = computed(() => (mode.value ? forms[mode.value] : null))
function open(m: Mode): void {
  const subnet_id = (filter.values.subnet_id as string | undefined) || subnets.all[0]?.id || ''
  single.reset({ subnet_id, hostname: '' })
  bulk.reset({ subnet_id, count: 1, hostname_prefix: '' })
  mode.value = m
}
const titles: Record<Mode, string> = { single: 'Allocate next-free', bulk: 'Bulk allocate' }

// --- ping ---
const pingResult = ref<Record<string, PingResult>>({})
const pinging = ref<Record<string, boolean>>({})
async function ping(a: IPAddress): Promise<void> {
  actionError.value = ''
  pinging.value = { ...pinging.value, [a.id]: true }
  try {
    pingResult.value = { ...pingResult.value, [a.id]: await store.ping(a.id) }
  } catch (e) {
    actionError.value = `Ping ${a.address}: ${describe(e)}`
  } finally {
    pinging.value = { ...pinging.value, [a.id]: false }
  }
}
// The button itself reports the last result, so feedback lands where the click was.
function pingLabel(id: string): string {
  const p = pingResult.value[id]
  return !p ? 'Ping' : p.available === false ? 'Unavailable' : p.alive ? `${p.rtt_ms ?? 0} ms` : 'No reply'
}
async function clearConflict(a: IPAddress): Promise<void> {
  actionError.value = ''
  try {
    const updated = await hostSync.clearConflict(a.id)
    store.items = store.items.map((x) => (x.id === a.id ? updated : x))
  } catch (e) {
    actionError.value = describe(e)
  }
}
async function removeAddr(a: IPAddress): Promise<void> {
  if (!(await confirm.ask({ title: `Release ${a.address}?`, danger: true, confirmLabel: 'Release' }))) return
  actionError.value = ''
  try {
    await store.remove(a.id)
  } catch (e) {
    actionError.value = describe(e)
  }
}
// Sortable columns are the server's sort fields (ADDRESS_LIST): sorting orders
// the whole list, not the visible page. Address sorts in inet order.
const columns: Column<IPAddress>[] = [
  { key: 'address', label: 'Address', sortable: true },
  { key: 'hostname', label: 'Hostname', sortable: true },
  { key: 'mac', label: 'MAC', sortable: true, hideOnStack: true },
  { key: 'link', label: 'Connected to', hideOnStack: true, format: addressLinkText },
  { key: 'address_type', label: 'Type', sortable: true, hideOnStack: true },
  { key: 'status', label: 'Status', width: 'sm', sortable: true },
  { key: 'ping', label: 'Ping', width: 'sm', format: (a) => { const p = pingResult.value[a.id]; return p ? (p.alive ? (p.rtt_ms ?? 0) + ' ms' : 'down') : '' } },
]
</script>

<template>
  <UiPage title="IP Addresses">
    <template #badges><UiLiveIndicator :connected="live.connected" /></template>
    <template #actions>
      <UiButton size="sm" :icon="canCreate ? 'mdi-plus' : 'mdi-lightbulb-on-outline'" data-test="address-new" @click="openPicker">{{ canCreate ? 'New address' : 'Suggest' }}</UiButton>
      <UiButton size="sm" variant="soft" icon="mdi-plus" @click="open('single')">Allocate</UiButton>
      <UiButton size="sm" variant="soft" icon="mdi-plus-box-multiple" @click="open('bulk')">Bulk</UiButton>
    </template>
    <template #filters>
      <UiForm :form="filter" class="w-full">
        <div class="grid grid-cols-2 gap-2 md:grid-cols-12 md:items-end">
          <div class="col-span-2 md:col-span-2"><UiSelect v-bind="filter.field('subnet_id')" label="Subnet" :options="subnetOptions" size="sm" @update:model-value="reload" /></div>
          <div class="md:col-span-2"><UiSelect v-bind="filter.field('status')" label="Status" :options="statusOptions" size="sm" @update:model-value="reload" /></div>
          <div class="md:col-span-2"><UiSelect v-bind="filter.field('address_type')" label="Type" :options="typeOptions" size="sm" @update:model-value="reload" /></div>
          <div class="md:col-span-2"><UiSelect id="address-report-filter" v-model="reportFilter" label="Host report" :options="reportOptions" size="sm" data-test="address-report-filter" @update:model-value="reload" /></div>
          <div class="md:col-span-2"><UiInput v-bind="filter.field('hostname')" label="Hostname" size="sm" @enter="reload" /></div>
          <div class="md:col-span-2"><UiInput v-bind="filter.field('mac')" label="MAC (full or partial)" size="sm" placeholder="0a5c or d2-f1" @enter="reload" /></div>
        </div>
      </UiForm>
    </template>
    <UiAlert v-if="store.error" kind="error" class="mb-3">{{ store.error }}</UiAlert>
    <UiAlert v-if="actionError" kind="error" class="mb-3">{{ actionError }}</UiAlert>
    <UiCard :padded="false">
      <UiDataTable :items="store.items" :columns="columns" :loading="store.loading" :total="store.total" :page="lq.page.value" :page-size="lq.pageSize.value" :sort="lq.sort.value" caption="IP addresses" empty-title="No addresses match" :row-attrs="(a) => ({ 'data-test': 'address-row-' + a.id })" data-test="addresses-table" @update:page="lq.setPage" @update:page-size="lq.setPageSize" @update:sort="lq.setSort">
        <template #cell-address="{ row }">{{ row.address }} <UiBadge v-if="row.is_primary" color="primary" size="xs">primary</UiBadge> <UiBadge v-if="row.report_state === 'not_reported'" color="neutral" size="xs">not reported</UiBadge> <UiBadge v-if="row.conflict" color="error" size="xs">conflict</UiBadge> <UiBadge v-if="row.origin === 'arp'" color="info" size="xs">from ARP</UiBadge></template>
        <template #cell-mac="{ row }">
          <span v-if="row.mac_address" class="inline-flex items-center gap-1">
            <span class="font-mono text-xs">{{ row.mac_address }}</span>
            <UiTooltip v-if="macSourceLabel(row)" :text="macSourceText(row, deviceName)"><UiBadge :color="macColors[macSourceLabel(row) as keyof typeof macColors]" size="xs" :data-test="'mac-source-' + row.id">{{ macSourceLabel(row) }}</UiBadge></UiTooltip>
            <UiTooltip v-if="row.mac_conflict" :text="'ARP reports ' + row.mac_conflict"><UiBadge color="warning" size="xs" :data-test="'mac-conflict-' + row.id">MAC conflict</UiBadge></UiTooltip>
          </span>
          <span v-else class="text-base-content/70">—</span>
        </template>
        <template #cell-link="{ row }"><UiTooltip v-if="row.link || row.links?.length" :text="addressLinkTitle(row)"><span class="text-xs" :data-test="'address-link-' + row.id">{{ addressLinkText(row) }}</span></UiTooltip><span v-else class="text-base-content/70">—</span></template>
        <template #cell-status="{ row }"><UiStatusChip :status="row.status" :colors="{ reserved: 'info', dhcp: 'accent', deprecated: 'warning', offline: 'neutral' }" /></template>
        <template #cell-ping="{ row }"><UiStatusChip v-if="pingResult[row.id]" :status="pingResult[row.id]!.alive ? 'alive' : 'down'" :label="pingResult[row.id]!.alive ? (pingResult[row.id]!.rtt_ms ?? 0) + ' ms' : 'down'" :colors="{ alive: 'success', down: 'neutral' }" /><span v-else class="text-base-content/70">—</span></template>
        <template #actions="{ row }">
          <UiButton size="xs" variant="text" :color="pingResult[row.id] ? (pingResult[row.id]!.alive ? 'success' : 'error') : 'primary'" icon="mdi-lan-pending" :loading="pinging[row.id] ?? false" :data-test="'address-ping-' + row.id" @click="ping(row)">{{ pingLabel(row.id) }}</UiButton>
          <UiButton v-if="row.conflict && canClear" size="xs" variant="text" icon="mdi-check-circle-outline" :data-test="'address-clear-' + row.id" @click="clearConflict(row)">Clear conflict</UiButton>
          <UiButton size="xs" variant="text" color="error" icon="mdi-delete-outline" icon-only label="Release" @click="removeAddr(row)" />
        </template>
      </UiDataTable>
    </UiCard>

    <AddressPicker v-model="picker" :subnets="subnetOptions" :devices="deviceOptions" :subnet-id="pickerSubnet" :can-create="canCreate" />

    <UiDrawer :model-value="mode !== null" :title="mode ? titles[mode] : ''" size="md" @update:model-value="mode = null">
      <UiForm v-if="current && mode" :form="current">
        <div class="flex flex-col gap-3">
          <UiSelect v-bind="current.field('subnet_id')" label="Subnet" :options="subnetOptions" :clearable="false" required />
          <UiInput v-if="mode === 'single'" v-bind="single.field('hostname')" label="Hostname (optional)" />
          <template v-if="mode === 'bulk'">
            <UiNumberInput v-bind="bulk.field('count')" label="Count" :min="1" :max="1024" required />
            <UiInput v-bind="bulk.field('hostname_prefix')" label="Hostname prefix (optional)" />
          </template>
        </div>
      </UiForm>
      <template #actions>
        <UiButton variant="text" @click="mode = null">Close</UiButton>
        <UiButton :loading="current?.submitting.value ?? false" @click="current?.submit()">Allocate</UiButton>
      </template>
    </UiDrawer>
  </UiPage>
</template>
