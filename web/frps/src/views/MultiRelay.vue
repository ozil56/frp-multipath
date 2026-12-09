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
        <el-table-column label="Status" width="150">
          <template #default="{ row }">
            <el-tag :type="row.state === 'ready' ? 'success' : 'info'">
              {{ row.state === 'ready' ? 'Ready' : 'Configured' }}
            </el-tag>
          </template>
        </el-table-column>
      </el-table>
    </el-card>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { multiRelay, type RelayTargets } from '../api/multiRelay'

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
const canSave = computed(() =>
  /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/.test(name.value.trim()) &&
  (mode.value === 'create' || /^[0-9a-f]{64}$/.test(pasted.value.trim())),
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
.credential-result { margin-top: 16px; }
.credential-result p { color: var(--el-text-color-secondary); margin-bottom: 0; }
@media (max-width: 600px) {
  .credential-form { display: grid; }
  .multi-relay-page { padding: 12px; }
}
</style>
