import { describe, expect, it } from 'vitest'
import { REPLY_LINE, replyLine } from '../src'
import cases from './reply-line-cases.json'

describe('the "In reply to …" line of republished comments (RFC-4 "What is republished")', () => {
  it('is built as pups-php builds it, for every case', () => {
    for (const c of cases) expect(replyLine(c.target, c.title ?? undefined, c.url ?? undefined) ?? null, c.name).toBe(c.expect)
  })

  it('is found again at the start of a comment, so that it is replaced rather than added twice', () => {
    const line = replyLine('https://tim.example/feed.json#p-12', 'Notes', undefined)!
    expect(`${line}<p>Agreed.</p>`.replace(REPLY_LINE, '')).toBe('<p>Agreed.</p>')
    expect(`<p>Agreed.</p>${line}`.replace(REPLY_LINE, '')).toBe(`<p>Agreed.</p>${line}`)
  })
})
