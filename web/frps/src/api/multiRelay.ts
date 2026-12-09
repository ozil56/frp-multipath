export interface RelayTarget {
  name: string
  source: 'file' | 'dashboard'
  editable: boolean
}

export interface RelayTargets {
  targets: RelayTarget[]
  ports?: RelayPorts
}

interface RelayPorts {
  udp: number
  tcp?: number
}

function normalizeRelayHost(value: string) {
  const host = value.trim()
  if (!host.includes(':')) return /^[A-Za-z0-9.-]+$/.test(host) ? host : ''
  const literal = host.startsWith('[') && host.endsWith(']') ? host : '[' + host + ']'
  if (!/^\[[0-9A-Fa-f:.]+\]$/.test(literal)) return ''
  try {
    return new URL('http://' + literal).hostname
  } catch {
    return ''
  }
}

export function formatRelayTOML(value: string, ports?: RelayPorts, legacy = false) {
  const host = normalizeRelayHost(value)
  if (!host || !ports) return ''
  const udp = JSON.stringify(host + ':' + ports.udp)
  const lines = ['[[relays]]']
  if (!legacy && ports.tcp === ports.udp) {
    lines.push('endpoint = ' + udp)
  } else {
    if (legacy) lines.push('name = ' + udp)
    lines.push((legacy ? 'address' : 'udpAddress') + ' = ' + udp)
    if (ports.tcp) lines.push('tcpAddress = ' + JSON.stringify(host + ':' + ports.tcp))
  }
  return lines.join('\n') + '\n'
}

interface Credential {
  name: string
  credential: string
}

async function request(path: string, options?: RequestInit) {
  const response = await fetch(path, options)
  if (!response.ok) {
    const text = response.headers.get('Content-Type')?.startsWith('text/plain')
      ? (await response.text()).trim()
      : `HTTP ${response.status}`
    throw new Error(text)
  }
  return response
}

const endpoint = '/api/multi-relay'

function targetPath(name: string) {
  return endpoint + '/targets/' + encodeURIComponent(name)
}

function change(path: string, method: string, body?: { name: string; credential?: string }) {
  return request(path, {
    method,
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
}

export const multiRelay = {
  list: async (): Promise<RelayTargets> => (await request(endpoint)).json(),
  credential: async (name: string, signal: AbortSignal): Promise<Credential> =>
    (await request(targetPath(name), { cache: 'no-store', signal })).json(),
  create: async (name: string): Promise<Credential> => (await change(endpoint, 'POST', { name })).json(),
  addExisting: async (name: string, credential: string) => {
    await change(endpoint + '/import', 'POST', { name, credential })
  },
  edit: async (originalName: string, name: string, credential: string) => {
    await change(targetPath(originalName), 'PATCH', { name, credential })
  },
  remove: async (name: string) => {
    await change(targetPath(name), 'DELETE')
  },
}
