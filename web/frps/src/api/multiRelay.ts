export interface RelayTargets {
  controllerURL?: string
  targets: { name: string; state: 'configured' | 'pending' | 'ready' }[]
}

interface Credential {
  name: string
  credential: string
}

async function request<T>(options?: RequestInit): Promise<T> {
  const response = await fetch('/api/multi-relay', options)
  if (!response.ok) {
    const text = response.headers.get('Content-Type')?.startsWith('text/plain')
      ? (await response.text()).trim()
      : `HTTP ${response.status}`
    throw new Error(text)
  }
  return response.json()
}

export const multiRelay = {
  list: () => request<RelayTargets>(),
  create: (name: string) =>
    request<Credential>({
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name }),
    }),
}
