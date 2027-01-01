// Rules started from what the log shows. Each is a draft for the editor:
// the match is as narrow as the entry allows, and the person widens it.
import type { LogEntry, Rule, RuleAction } from '../api/types'
import { shortURL } from './http'

// The parts of a recorded response that belong to that one connection or
// that moment. The proxy frames the mock itself, and the body was stored
// decoded.
const NOT_MOCKED = new Set([
  'connection',
  'content-encoding',
  'content-length',
  'date',
  'keep-alive',
  'proxy-connection',
  'trailer',
  'transfer-encoding',
  'upgrade',
])

function rule(name: string, url: string, method: string, action: RuleAction): Rule {
  return { id: '', enabled: true, name, url, method, filter: '', action }
}

// A literal string for a Go regular expression.
function escapeRegex(s: string): string {
  return s.replace(/[\\^$.*+?()[\]{}|]/g, '\\$&')
}

// The port is part of the host here, as it is part of the URL.
function hostPattern(url: string): string {
  return `^https?://${escapeRegex(shortURL(url).host)}/`
}

// mockable says the log holds a whole response to answer with.
export function mockable(e: LogEntry): boolean {
  const r = e.response

  return !!r && !e.tunnel && !e.websocket && !r.body_truncated && !r.body_streamed
}

// The same answer for the same path, whatever the query. A binary body
// does not survive an editor, so that one is answered from the log.
export function mockRule(e: LogEntry): Rule {
  const response = e.response!
  const path = shortURL(e.url).path.split('?')[0]!
  const url = `^${escapeRegex(e.url.split(/[?#]/)[0]!)}(\\?|$)`
  const name = `Mock ${e.method} ${path}`

  if (response.body_binary) {
    return rule(name, url, e.method, { type: 'replay', query: `req.id = "${e.id}"` })
  }

  return rule(name, url, e.method, {
    type: 'mock',
    status: response.status_code,
    headers: response.headers.filter((h) => !NOT_MOCKED.has(h.name.toLowerCase())),
    body: response.body,
  })
}

export function blockRule(url: string): Rule {
  return rule(`Block ${shortURL(url).host}`, hostPattern(url), '', { type: 'block', status: 502 })
}

export function redirectRule(url: string): Rule {
  return rule(`${shortURL(url).host} to localhost`, hostPattern(url), '', {
    type: 'rewrite_url',
    replace: 'http://localhost:3000/',
  })
}

// Answers from the log entries a filter selects.
export function replayRule(query: string, name = ''): Rule {
  return rule(name || `Replay ${query}`.slice(0, 80), '', '', { type: 'replay', query })
}
