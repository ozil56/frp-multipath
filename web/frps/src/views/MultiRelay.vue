<template>
  <div class="multi-relay-page" v-loading="loading">
    <div class="page-header">
      <h1 class="page-title">Multi-Relay</h1>
      <el-button :disabled="busy" @click="refresh">Refresh</el-button>
    </div>

    <el-alert v-if="error" :title="error" type="error" :closable="false" show-icon />

    <el-card v-if="data" shadow="never">
      <template #header><h2>Manage credentials</h2></template>
      <el-radio-group v-model="mode" :disabled="busy" aria-label="Credential action" @change="clearResult">
        <el-radio-button value="create">Generate new</el-radio-button>
        <el-radio-button value="paste">Paste existing</el-radio-button>
      </el-radio-group>
      <form @submit.prevent="saveCredential" class="credential-form">
        <div class="name-field">
          <label for="multi-relay-target">Target name</label>
          <el-input id="multi-relay-target" v-model="name" :disabled="busy" maxlength="64" placeholder="Example: office-pc" />
        </div>
        <div v-if="mode === 'paste'" class="name-field">
          <label for="multi-relay-paste">Existing credential</label>
          <el-input id="multi-relay-paste" v-model="pasted" type="password" autocomplete="off" show-password :disabled="busy" />
        </div>
        <el-button type="primary" native-type="submit" :loading="busy" :disabled="!canSave">
          {{ mode === 'create' ? 'Create credential' : 'Add credential' }}
        </el-button>
      </form>
      <p v-if="saved" role="status">Credential for {{ saved }} saved on this relay.</p>
      <div v-if="created" class="credential-result">
        <label for="multi-relay-credential">Credential for {{ created.name }}</label>
        <div class="credential-row">
          <el-input id="multi-relay-credential" :model-value="created.credential" readonly />
          <el-button @click="copy">{{ copied ? 'Copied' : 'Copy' }}</el-button>
        </div>
        <p>Paste the same target name and credential on each relay you use. Enter them in frpc and frpc-access.</p>
      </div>
    </el-card>

    <el-card v-if="data" shadow="never">
      <template #header><h2>Targets</h2></template>
      <el-table :data="data.targets" empty-text="No targets">
        <el-table-column prop="name" label="Target" />
        <el-table-column label="Source" min-width="115">
          <template #default="{ row }">
            {{ row.source === 'file' ? 'Config file' : 'Dashboard' }}
          </template>
        </el-table-column>
        <el-table-column label="Actions" width="138">
          <template #default="{ row }">
            <template v-if="row.editable">
              <el-button link type="primary" :disabled="busy" @click="openAction('edit', row)">Edit</el-button>
              <el-button link type="danger" :disabled="busy" @click="openAction('delete', row)">Delete</el-button>
            </template>
            <span v-else>File only</span>
          </template>
        </el-table-column>
      </el-table>
    </el-card>
    <el-dialog
      v-model="showAction"
      :title="action === 'edit' ? 'Edit target' : 'Delete target'"
      width="min(480px, calc(100% - 32px))"
      :close-on-click-modal="false"
      :close-on-press-escape="!busy"
      :show-close="!busy"
      @closed="closeAction"
    >
      <el-alert v-if="actionError" :title="actionError" type="error" :closable="false" show-icon />
      <form id="multi-relay-action" v-if="selected" @submit.prevent="applyAction">
        <template v-if="action === 'edit'">
          <div class="edit-field">
            <label for="multi-relay-edit-name">Target name</label>
            <el-input id="multi-relay-edit-name" v-model="editedName" :disabled="busy" maxlength="64" />
          </div>
          <div class="edit-field">
            <label for="multi-relay-edit-key">New credential</label>
            <el-input
              id="multi-relay-edit-key"
              v-model="editedKey"
              type="password"
              autocomplete="off"
              show-password
              :disabled="busy"
              placeholder="Leave blank to keep the current credential"
            />
          </div>
          <p>Changing the name or credential disconnects this target on this relay. Update both client configurations and any other relays you use.</p>
        </template>
        <p v-else>Delete <strong>{{ selected.name }}</strong> from this relay? Its connections on this relay will close.</p>
        <p v-if="selected.source === 'file'">This change is saved on this relay and overrides the original entry in relay.json.</p>
      </form>
      <template #footer>
        <el-button :disabled="busy" @click="showAction = false">Cancel</el-button>
        <el-button
          :type="action === 'delete' ? 'danger' : 'primary'"
          native-type="submit"
          form="multi-relay-action"
          :loading="busy"
          :disabled="action === 'edit' && !canEdit"
        >
          {{ action === 'delete' ? 'Delete target' : 'Save changes' }}
        </el-button>
      </template>
    </el-dialog>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { multiRelay, type RelayTarget, type RelayTargets } from '../api/multiRelay'

const data = ref<RelayTargets>()
const name = ref('')
const mode = ref('create')
const pasted = ref('')
const saved = ref('')
const created = ref<{ name: string; credential: string }>()
const loading = ref(false)
const busy = ref(false)
const copied = ref(false)
const error = ref('')
const action = ref<'edit' | 'delete'>('edit')
const showAction = ref(false)
const selected = ref<RelayTarget>()
const editedName = ref('')
const editedKey = ref('')
const actionError = ref('')
const targetPattern = /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/
const keyPattern = /^[0-9a-f]{64}$/
const canEdit = computed(() =>
  targetPattern.test(editedName.value.trim()) &&
  (editedKey.value.trim() === '' || keyPattern.test(editedKey.value.trim())),
)
const canSave = computed(() =>
  targetPattern.test(name.value.trim()) &&
  (mode.value === 'create' || keyPattern.test(pasted.value.trim())),
)

async function refresh() {
  loading.value = true
  error.value = ''
  try {
    data.value = await multiRelay.list()
  } catch (e) {
    error.value = e instanceof Error ? e.message : 'Could not load relay targets'
  } finally {
    loading.value = false
  }
}

function clearResult() {
  copied.value = false
  created.value = undefined
  saved.value = ''
  error.value = ''
  pasted.value = ''
}

async function saveCredential() {
  if (!canSave.value || busy.value) return
  busy.value = true
  copied.value = false
  created.value = undefined
  saved.value = ''
  error.value = ''
  const target = name.value.trim()
  try {
    if (mode.value === 'create') {
      created.value = await multiRelay.create(target)
    } else {
      await multiRelay.addExisting(target, pasted.value.trim())
      pasted.value = ''
      saved.value = target
    }
    await refresh()
  } catch (e) {
    error.value = e instanceof Error ? e.message : 'Could not save credential'
  } finally {
    busy.value = false
  }
}

function openAction(kind: 'edit' | 'delete', target: RelayTarget) {
  closeAction()
  action.value = kind
  selected.value = target
  editedName.value = target.name
  showAction.value = true
}

function closeAction() {
  selected.value = undefined
  editedName.value = ''
  editedKey.value = ''
  actionError.value = ''
}

async function applyAction() {
  const target = selected.value
  if (!target || busy.value || (action.value === 'edit' && !canEdit.value)) return
  busy.value = true
  actionError.value = ''
  try {
    if (action.value === 'edit') {
      await multiRelay.edit(target.name, editedName.value.trim(), editedKey.value.trim())
    } else {
      await multiRelay.remove(target.name)
    }
    if (created.value?.name === target.name || saved.value === target.name) clearResult()
    editedKey.value = ''
    showAction.value = false
    await refresh()
  } catch (e) {
    actionError.value = e instanceof Error ? e.message : 'Could not update the target'
  } finally {
    busy.value = false
  }
}

async function copy() {
  if (!created.value) return
  try {
    await navigator.clipboard.writeText(created.value.credential)
    copied.value = true
  } catch {
    error.value = 'Clipboard unavailable. Select the credential and copy it manually.'
  }
}

onMounted(refresh)
</script>

<style scoped>
.multi-relay-page {
  display: grid;
  gap: 16px;
  max-width: 920px;
  margin: 0 auto;
  padding: 20px;
}
.page-header,
.credential-form,
.credential-row {
  display: flex;
  align-items: end;
  gap: 12px;
}
.page-header {
  justify-content: space-between;
  align-items: center;
}
.credential-form { margin-top: 12px; }
h1, h2 { margin: 0; }
h2 { font-size: 16px; }
label { display: block; margin-bottom: 6px; }
.name-field { flex: 1; }
.edit-field { margin-top: 12px; }
.credential-result { margin-top: 16px; }
.credential-result p { color: var(--el-text-color-secondary); margin-bottom: 0; }
@media (max-width: 600px) {
  .credential-form { display: grid; }
  .multi-relay-page { padding: 12px; }
}
</style>
