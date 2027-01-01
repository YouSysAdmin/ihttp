<script setup lang="ts">
// A phone or a tablet through the proxy: the address to type into its
// Wi-Fi settings, and a QR code for the page the proxy serves itself,
// which has the certificate and the same steps written out.
import { computed, onMounted, ref } from 'vue'
import { infoApi } from '../../api/info'
import { apiErrorMessage } from '../../api/client'
import type { Phone } from '../../api/types'
import CopyButton from '../../components/CopyButton.vue'
import Notice from '../../components/Notice.vue'

const phone = ref<Phone | null>(null)
const error = ref('')
const host = ref('')

const address = computed(
  () => phone.value?.addresses.find((a) => a.host === host.value) ?? phone.value?.addresses[0],
)

// The quiet zone a scanner needs around the code is four modules.
const viewBox = computed(() => {
  const size = address.value?.qr.size ?? 0

  return `-4 -4 ${size + 8} ${size + 8}`
})

onMounted(async () => {
  try {
    phone.value = (await infoApi.phone()).data
    host.value = phone.value.addresses[0]?.host ?? ''
  } catch (e) {
    error.value = apiErrorMessage(e, 'Could not read the addresses of this machine')
  }
})
</script>

<template>
  <div class="card">
    <div class="card-header">
      <h2>Phone or tablet</h2>
    </div>
    <div class="card-body">
      <Notice v-if="error" kind="danger">
        <p>{{ error }}</p>
      </Notice>
      <Notice v-else-if="phone && !phone.reachable" kind="warning">
        <p>
          The proxy listens on this machine alone, so no other device reaches it. Start ihttp with
          <code>--proxy-addr :{{ phone.port }}</code> to let them in.
        </p>
      </Notice>
      <Notice v-else-if="phone && !address" kind="warning">
        <p>This machine has no network address another device could use.</p>
      </Notice>

      <div v-else-if="phone && address" class="phone">
        <svg
          class="phone-qr"
          :viewBox="viewBox"
          role="img"
          :aria-label="`QR code for ${address.url}`"
          shape-rendering="crispEdges"
        >
          <path :d="address.qr.path" />
        </svg>
        <div>
          <p class="text-sm text-muted mb-3">
            On the same network, scan the code or open the address in the phone's browser. The page
            has the certificate and the steps for iOS and Android.
          </p>
          <dl class="facts">
            <template v-if="phone.addresses.length > 1">
              <dt>Network</dt>
              <dd>
                <select v-model="host" class="form-select">
                  <option v-for="a in phone.addresses" :key="a.host" :value="a.host">
                    {{ a.interface }} - {{ a.host }}
                  </option>
                </select>
              </dd>
            </template>
            <dt>Page</dt>
            <dd class="flex items-center gap-2">
              <code>{{ address.url }}</code>
              <CopyButton :value="address.url" label="Copy" />
            </dd>
            <dt>Proxy server</dt>
            <dd>
              <code>{{ address.host }}</code>
            </dd>
            <dt>Port</dt>
            <dd>
              <code>{{ phone.port }}</code>
            </dd>
          </dl>
          <p class="text-sm text-muted mt-3">
            Nothing opens? A firewall on this machine, or a network that keeps its devices apart, is
            in the way.
          </p>
        </div>
      </div>
    </div>
  </div>
</template>
