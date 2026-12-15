import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from './client'

afterEach(() => vi.unstubAllGlobals())

describe('api client', () => {
  it('requests under /api/v1 and parses JSON', async () => {
    const fetch = vi.fn<(req: Request) => Promise<Response>>(
      async () =>
        new Response(
          JSON.stringify({ name: 'EasyBackup', version: '0.0.0-dev', apiVersion: 1, setupRequired: true }),
          {
            headers: { 'Content-Type': 'application/json' },
          },
        ),
    )
    vi.stubGlobal('fetch', fetch)
    const { data } = await api.GET('/system/info')
    expect(data?.setupRequired).toBe(true)
    const req = fetch.mock.calls[0]?.[0]
    expect(new URL(req!.url).pathname).toBe('/api/v1/system/info')
  })
})
