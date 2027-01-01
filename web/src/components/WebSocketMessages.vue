<script setup lang="ts">
// The messages of a WebSocket connection: the list on the left, newest
// first because a connection is watched as it goes, the selected payload
// on the right. A `lead` slot renders the page's own tab strip, so this
// sits under the same row as Request and Response.
import { computed, onMounted, ref, watch } from 'vue'
import { reqlogsApi } from '../api/reqlogs'
import { apiErrorMessage } from '../api/client'
import type { WebSocketInfo, WsMessage, WsMessageSummary } from '../api/types'
import { useLiveEvents } from '../composables/useLiveEvents'
import { formatClock } from '../composables/formatDate'
import { humanSize } from '../composables/humanSize'
import BodyView from './BodyView.vue'
import EmptyState from './EmptyState.vue'
import FormDialog from './FormDialog.vue'
import FormField from './FormField.vue'

const props = defineProps<{
  entryId: string
  info: WebSocketInfo | null
}>()

// The count the page shows on its tab: what is loaded here is the truth
// while the connection is open and the stored figure lags.
const emit = defineEmits<{ (e: 'count', n: number): void }>()

const messages = ref<WsMessageSummary[]>([])
const more = ref(false)
const loading = ref(false)
const selected = ref<WsMessage | null>(null)

// The newest is first, the oldest loaded is last.
const newestSeq = computed(() => messages.value[0]?.seq ?? 0)
const oldestSeq = computed(() => messages.value.at(-1)?.seq ?? 0)

watch(newestSeq, (n) => emit('count', n))

// A page for an entry that is no longer shown is dropped.
async function load(reset = false) {
  const id = props.entryId
  loading.value = true
  try {
    const res = await reqlogsApi.messages(id, { before: reset ? 0 : oldestSeq.value })
    if (id !== props.entryId) return
    messages.value = reset ? res.data.messages : [...messages.value, ...res.data.messages]
    more.value = res.data.more
  } catch {
    if (reset && id === props.entryId) messages.value = []
  } finally {
    if (id === props.entryId) loading.value = false
  }
}

// The message last asked for.
let asked = 0

async function open(m: WsMessageSummary) {
  const id = props.entryId
  asked = m.seq
  try {
    const res = await reqlogsApi.message(id, m.seq)
    // A slower answer must not replace what was opened since.
    if (id !== props.entryId || asked !== m.seq) return
    selected.value = res.data.message
  } catch {
    if (id === props.entryId && asked === m.seq) selected.value = null
  }
}

const contentType = computed(() =>
  selected.value?.opcode === 'text' && !selected.value.compressed
    ? 'text/plain'
    : 'application/octet-stream',
)

// While the connection is open the list is the count: it grows with the
// live events, the stored figure catches up behind it.
const footer = computed(() => {
  const n = props.info?.closed_at
    ? (props.info.messages ?? messages.value.length)
    : Math.max(messages.value.length, props.info?.messages ?? 0)
  const count = `${n} ${n === 1 ? 'message' : 'messages'}`
  if (!props.info?.closed_at) return `${count}, open`
  const code = props.info.close_code ? `closed ${props.info.close_code}` : 'closed'
  const reason = props.info.close_reason ? ` ${props.info.close_reason}` : ''
  const dropped = props.info.dropped ? `, ${props.info.dropped} not recorded` : ''
  return `${count}, ${code}${reason}${dropped}`
})

// A live message goes on top. Ones that arrived while the first page was
// loading may already be in it, so the seq decides.
useLiveEvents({
  'reqlog.message': (m: WsMessageSummary) => {
    if (m.entry_id !== props.entryId) return
    if (m.seq <= newestSeq.value) return
    messages.value = [m, ...messages.value]
  },
})

// What the proxy did to a message, as a badge on its row.
function mark(m: WsMessageSummary): string {
  if (m.dropped) return 'dropped'
  if (m.injected) return 'injected'
  return m.edited ? 'edited' : ''
}

// A message of our own, to either side of the open connection.
const showSend = ref(false)
const outgoing = ref<{ direction: 'in' | 'out'; payload: string; base64: boolean }>({
  direction: 'out',
  payload: '',
  base64: false,
})
const sendError = ref('')
const sending = ref(false)

// Starts from the message on show, which is usually the one to repeat.
function openSend() {
  const m = selected.value
  sendError.value = ''

  if (m && !m.payload_binary && !m.payload_truncated && m.opcode === 'text') {
    outgoing.value = { direction: m.direction, payload: m.payload, base64: false }
  }

  showSend.value = true
}

async function sendMessage() {
  sending.value = true
  sendError.value = ''
  try {
    await reqlogsApi.sendMessage(props.entryId, outgoing.value)
    showSend.value = false
  } catch (e) {
    sendError.value = apiErrorMessage(e, 'The message was not sent')
  } finally {
    sending.value = false
  }
}

watch(
  () => props.entryId,
  () => {
    showSend.value = false
    selected.value = null
    void load(true)
  },
)
onMounted(() => void load(true))
</script>

<template>
  <div class="message-pane message-pane--fill ws-pane">
    <div class="strip">
      <slot name="lead"></slot>
      <div class="strip-end">
        <span class="text-xs text-muted">{{ footer }}</span>
        <button
          v-if="!info?.closed_at"
          type="button"
          class="btn btn-secondary btn-sm"
          @click="openSend"
        >
          Send a message
        </button>
      </div>
    </div>

    <div class="ws-split">
      <div class="ws-list">
        <EmptyState
          v-if="messages.length === 0 && !loading"
          title="No messages yet"
          text="Frames appear here as they pass."
        />
        <button
          v-for="m in messages"
          :key="m.seq"
          type="button"
          class="ws-row"
          :class="{ selected: selected?.seq === m.seq, in: m.direction === 'in' }"
          @click="open(m)"
        >
          <span
            class="ws-dir"
            :title="m.direction === 'in' ? 'from the server' : 'from the client'"
          >
            {{ m.direction === 'in' ? '<-' : '->' }}
          </span>
          <span class="badge badge-neutral ws-opcode">{{ m.opcode }}</span>
          <span class="ws-preview code-font truncate">{{
            m.preview ||
            (m.opcode === 'close' && m.close_code ? `${m.close_code} ${m.close_reason ?? ''}` : '')
          }}</span>
          <span class="ws-meta">
            <span
              v-if="mark(m)"
              class="badge"
              :class="m.dropped ? 'badge-danger' : 'badge-warning'"
              >{{ mark(m) }}</span
            >
            {{ humanSize(m.size) }}
          </span>
          <span class="ws-meta">{{ formatClock(m.timestamp) }}</span>
        </button>
        <div v-if="more" class="list-more">
          <button
            type="button"
            class="btn btn-secondary btn-sm"
            :disabled="loading"
            @click="load()"
          >
            {{ loading ? 'Loading...' : 'Load older' }}
          </button>
        </div>
      </div>

      <div class="ws-body">
        <EmptyState
          v-if="!selected"
          title="Select a message"
          text="Its payload is shown here, as text or as a hex dump."
        />
        <BodyView
          v-else
          :key="selected.seq"
          :body="selected.payload"
          :content-type="contentType"
          :binary="selected.payload_binary"
          :size="selected.payload_size"
          :truncated="selected.payload_truncated"
          :raw-url="`/api/request-logs/${entryId}/messages/${selected.seq}/body`"
          :decode-url="
            selected.payload_binary
              ? `/api/request-logs/${entryId}/messages/${selected.seq}/protobuf`
              : ''
          "
          fill
        />
      </div>
    </div>

    <FormDialog
      v-if="showSend"
      title="Send a message"
      size="modal-w560"
      submit-label="Send"
      :error="sendError"
      :saving="sending"
      @close="showSend = false"
      @submit="sendMessage"
    >
      <FormField label="To">
        <select v-model="outgoing.direction" class="form-select">
          <option value="out">The server, as if the client sent it</option>
          <option value="in">The client, as if the server sent it</option>
        </select>
      </FormField>
      <FormField
        label="Message"
        hint="Goes out as it is written here. Rules and holding do not apply to it."
      >
        <textarea
          v-model="outgoing.payload"
          class="form-textarea code-font"
          rows="8"
          spellcheck="false"
        ></textarea>
      </FormField>
      <label class="checkbox-label">
        <input v-model="outgoing.base64" type="checkbox" />
        This is base64, send the bytes as a binary message
      </label>
    </FormDialog>
  </div>
</template>
