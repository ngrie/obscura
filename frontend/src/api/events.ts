import type { Job, SessionEndReason } from './types'

export interface JobEventHandlers {
  onJobs: (jobs: Job[]) => void
  /** The server ends the stream on purpose (vault locked, session gone). */
  onEnd: (reason: SessionEndReason) => void
  /**
   * The connection broke. The browser reconnects on its own unless the
   * server answered with an error status; `closed` tells which case it is.
   */
  onError: (closed: boolean) => void
}

export function subscribeJobs(handlers: JobEventHandlers): () => void {
  const source = new EventSource('/api/jobs/events')
  source.addEventListener('jobs', (e) => {
    try {
      const data = JSON.parse((e as MessageEvent<string>).data) as { jobs?: Job[] }
      handlers.onJobs(data.jobs ?? [])
    } catch {
      // ignore malformed events
    }
  })
  source.addEventListener('end', (e) => {
    source.close()
    let reason: SessionEndReason = 'session_ended'
    try {
      const data = JSON.parse((e as MessageEvent<string>).data) as { reason?: string }
      if (data.reason === 'locked') reason = 'locked'
    } catch {
      // keep the default reason
    }
    handlers.onEnd(reason)
  })
  source.addEventListener('error', () => {
    handlers.onError(source.readyState === EventSource.CLOSED)
  })
  return () => source.close()
}
