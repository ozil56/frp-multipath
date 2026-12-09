<template>
  <div class="multi-relay-page" v-loading="loading">
    <div class="page-header">
      <h1 class="page-title">Multi-Relay</h1>
      <el-button :disabled="busy" @click="refresh">Refresh</el-button>
    </div>

    <el-alert v-if="error" :title="error" type="error" :closable="false" show-icon />

    <el-card v-if="data?.controllerURL" shadow="never">
      This relay receives targets from the controller.
      <el-link :href="`${data.controllerURL.replace(/\/$/, '')}/static/#/multi-relay`" type="primary">
        Open Multi-Relay controller
      </el-link>
    </el-card>

    <el-card v-else-if="data" shadow="never">
      <template #header><h2>Create a credential</h2></template>
      <form @submit.prevent="create" class="create-form">
        <div class="name-field">
          <label for="multi-relay-target">Target name</label>
          <el-input id="multi-relay-target" v-model="name" maxlength="64" placeholder="Example: office-pc" />
        </div>
        <el-button type="primary" native-type="submit" :loading="busy" :disabled="!validName">
          Create credential
        </el-button>
      </form>
      <div v-if="created" class="credential-result">
        <label for="multi-relay-credential">Credential for {{ created.name }}</label>
        <div class="credential-row">
          <el-input id="multi-relay-credential" :model-value="created.credential" readonly />
          <el-button @click="copy">{{ copied ? 'Copied' : 'Copy' }}</el-button>
        </div>
        <p>Use the same target name and credential in frpc and frpc-access.</p>
      </div>
    </el-card>

    <el-card v-if="data" shadow="never">
      <template #header><h2>Targets</h2></template>
      <el-table :data="data.targets" empty-text="No targets">
        <el-table-column prop="name" label="Target" />
        <el-table-column label="Status" width="150">
          <template #default="{ row }">
            <el-tag :type="row.state === 'pending' ? 'warning' : 'info'">
              {{ row.state === 'pending' ? 'Sync pending' : row.state === 'ready' ? 'Ready' : 'Configured' }}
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
const created = ref<{ name: string; credential: string }>()
const loading = ref(false)
const busy = ref(false)
const copied = ref(false)
const error = ref('')
const validName = computed(() => /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$/.test(name.value.trim()))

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

async function create() {
  if (!validName.value || busy.value) return
  busy.value = true
  error.value = ''
  copied.value = false
  created.value = undefined
  try {
    created.value = await multiRelay.create(name.value.trim())
    await refresh()
  } catch (e) {
    error.value = e instanceof Error ? e.message : 'Could not create credential'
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
.create-form,
.credential-row {
  display: flex;
  align-items: end;
  gap: 12px;
}
.page-header {
  justify-content: space-between;
  align-items: center;
}
h1, h2 { margin: 0; }
h2 { font-size: 16px; }
label { display: block; margin-bottom: 6px; }
.name-field { flex: 1; }
.credential-result { margin-top: 16px; }
.credential-result p { color: var(--el-text-color-secondary); margin-bottom: 0; }
@media (max-width: 600px) {
  .create-form { display: grid; }
  .multi-relay-page { padding: 12px; }
}
</style>
