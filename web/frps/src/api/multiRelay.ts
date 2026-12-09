export interface RelayTargets {
  targets: { name: string; state: 'configured' | 'ready' }[]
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

function post(path: string, body: { name: string; credential?: string }) {
  return request(path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
}

export const multiRelay = {
  list: async (): Promise<RelayTargets> => (await request(endpoint)).json(),
  create: async (name: string): Promise<Credential> => (await post(endpoint, { name })).json(),
  addExisting: async (name: string, credential: string) => {
    await post(endpoint + '/import', { name, credential })
  },
}
