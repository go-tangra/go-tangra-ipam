<script setup lang="ts">
// Create an IP address, as in go-tangra v3: choose a subnet, get addresses that
// were just checked on the network (ping and common TCP ports), pick one, fill
// in the details and save. Without addresses:manage it only finds addresses.
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { UiAlert, UiBadge, UiButton, UiDrawer, UiForm, UiIcon, UiInput, UiSelect, UiTextarea, type SelectOption } from '@go-tangra/ui'
import { useZodForm } from '@go-tangra/ui/forms'
import { useAddresses } from '@/stores/addresses'
import { ADDRESS_STATUSES, createAddressSchema } from '@/schemas'
import type { CheckState, SuggestedAddress } from '@/api/types'
import { ApiError, describe } from '@/api/client'

const props = defineProps<{ modelValue: boolean; subnets: SelectOption[]; devices: SelectOption[]; subnetId?: string | undefined; canCreate: boolean }>()
const emit = defineEmits<{ (e: 'update:modelValue', v: boolean): void }>()

const SUGGESTIONS = 5
/** Shown addresses to pass over on Refresh; the server accepts up to 512. */
const MAX_SKIP = 100

const store = useAddresses()
const statusOptions: SelectOption[] = ADDRESS_STATUSES.map((s) => ({ title: s, value: s }))
const suggestions = ref<SuggestedAddress[]>([])
const total = ref<number | null>(null)
const checking = ref(false)
const error = ref('')
let skipped: string[] = []
let abort: AbortController | null = null

const form = useZodForm(createAddressSchema, {
  onSubmit: async (v) => {
    try {
      return await store.create(v)
    } catch (e) {
      // Someone recorded the address meanwhile: say so and offer others.
      if (e instanceof ApiError && e.reason === 'conflict') {
        void refresh()
        form.setFieldError('address', 'This address was just taken. Pick another one.')
        return null
      }
      throw e
    }
  },
  onSuccess: (a) => { if (a) close() },
})
const subnet = computed(() => String(form.values.subnet_id ?? ''))
const picked = computed(() => String(form.values.address ?? ''))

function close(): void {
  emit('update:modelValue', false)
}
function clear(): void {
  abort?.abort()
  abort = null
  suggestions.value = []
  total.value = null
  checking.value = false
  error.value = ''
  skipped = []
}
async function load(): Promise<void> {
  abort?.abort()
  if (!subnet.value) return
  const ctl = new AbortController()
  abort = ctl
  checking.value = true
  error.value = ''
  suggestions.value = []
  try {
    let res = await store.suggestDetailed(subnet.value, SUGGESTIONS, skipped, ctl.signal)
    if (!res.addresses.length && skipped.length) {
      skipped = [] // every free address was shown: start over from the first
      res = await store.suggestDetailed(subnet.value, SUGGESTIONS, skipped, ctl.signal)
    }
    if (abort !== ctl) return
    suggestions.value = res.addresses
    total.value = res.total_unallocated
  } catch (e) {
    if (abort === ctl) error.value = describe(e)
  } finally {
    if (abort === ctl) checking.value = false
  }
}
/** Other addresses than the ones on screen. */
function refresh(): Promise<void> {
  skipped = [...skipped, ...suggestions.value.map((s) => s.address)].slice(-MAX_SKIP)
  return load()
}
function pickSubnet(): void {
  form.field('address')['onUpdate:modelValue']('')
  clear()
  void load()
}
function pick(address: string): void {
  form.field('address')['onUpdate:modelValue'](address)
}

watch(() => props.modelValue, (open) => {
  clear()
  if (!open) return
  form.reset({ subnet_id: props.subnetId ?? '', address: '', hostname: '', status: 'active', device_id: undefined, mac_address: '', description: '' })
  void load()
}, { immediate: true })
onBeforeUnmount(clear)

const colors = { free: 'success', in_use: 'error', unverified: 'warning' } as const
const pingText: Record<CheckState, string> = { free: 'No ping reply', in_use: 'Answers ping', unverified: 'Ping not checked' }
const portsText: Record<CheckState, string> = { free: 'Ports closed', in_use: 'Open ports', unverified: 'Ports not checked' }
</script>

<template>
  <UiDrawer :model-value="modelValue" :title="canCreate ? 'Create IP address' : 'Find free addresses'" size="md" @update:model-value="close">
    <UiForm :form="form">
      <div class="flex flex-col gap-3">
        <UiSelect v-bind="form.field('subnet_id')" label="Subnet" :options="subnets" :clearable="false" required @change="pickSubnet" />

        <section v-if="subnet" class="flex flex-col gap-2" aria-labelledby="address-suggestions" :aria-busy="checking" data-test="address-suggestions">
          <div class="flex items-center justify-between">
            <h3 id="address-suggestions" class="text-sm font-medium">Suggested available addresses</h3>
            <UiButton size="xs" variant="soft" icon="mdi-refresh" :loading="checking" data-test="suggest-refresh" @click="refresh">Refresh</UiButton>
          </div>
          <p v-if="checking" class="py-3 text-center text-sm text-base-content/70" role="status">Checking addresses on the network…</p>
          <UiAlert v-else-if="error" kind="error">{{ error }}</UiAlert>
          <UiAlert v-else-if="!suggestions.length" kind="info">No available address found in this subnet.</UiAlert>
          <ul v-else class="flex flex-col gap-2">
            <li v-for="s in suggestions" :key="s.address">
              <component
                :is="canCreate ? 'button' : 'div'"
                :type="canCreate ? 'button' : undefined"
                class="flex w-full flex-col gap-1 rounded-box border px-3 py-2 text-left"
                :class="[picked === s.address ? 'border-primary bg-primary/10' : 'border-base-content/20', canCreate ? 'cursor-pointer hover:border-primary hover:bg-base-200' : '']"
                :aria-pressed="canCreate ? picked === s.address : undefined"
                :data-test="'suggestion-' + s.address"
                @click="canCreate && pick(s.address)"
              >
                <span class="flex w-full items-center justify-between">
                  <span class="font-mono text-sm font-medium">{{ s.address }}</span>
                  <UiIcon v-if="picked === s.address" name="mdi-check-circle-outline" class="text-primary" />
                </span>
                <span class="flex flex-wrap gap-1">
                  <UiBadge :color="colors[s.ping]" soft size="xs">{{ pingText[s.ping] }}</UiBadge>
                  <UiBadge :color="colors[s.ports]" soft size="xs">{{ portsText[s.ports] }}</UiBadge>
                </span>
              </component>
            </li>
          </ul>
          <p v-if="!checking && total !== null" class="text-xs text-base-content/70" data-test="suggest-total">{{ total }} addresses not recorded in this subnet</p>
        </section>

        <template v-if="canCreate">
          <UiInput v-bind="form.field('address')" label="IP address" required />
          <UiInput v-bind="form.field('hostname')" label="Hostname" />
          <UiSelect v-bind="form.field('status')" label="Status" :options="statusOptions" :clearable="false" required />
          <UiSelect v-bind="form.field('device_id')" label="Device" :options="devices" />
          <UiInput v-bind="form.field('mac_address')" label="MAC address" placeholder="00:1a:2b:3c:4d:5e" />
          <UiTextarea v-bind="form.field('description')" label="Description" :rows="3" />
        </template>
      </div>
    </UiForm>
    <template #actions>
      <UiButton variant="text" @click="close">Close</UiButton>
      <UiButton v-if="canCreate" :loading="form.submitting.value" data-test="address-create" @click="form.submit()">Create</UiButton>
    </template>
  </UiDrawer>
</template>
