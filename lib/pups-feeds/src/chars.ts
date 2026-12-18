/**
 * The character check of pups-ui's sanitize.ts (hasUnsafeChars), for values this package checks itself: it has no
 * dependencies. C0 and C1 control characters, invisible characters, the noncharacters U+FDD0-U+FDEF, the specials block
 * and lone surrogates. Keep it the same as in pups-ui.
 */
const UNSAFE = /[\u0000-\u001f\u007f-\u009f؜​‎‏‪-‮⁠-⁩﷐-﷯﻿￰-￿]|[\ud800-\udbff](?![\udc00-\udfff])|(?<![\ud800-\udbff])[\udc00-\udfff]/

/** A single line of at most `max` characters without control, invisible or specials characters. */
export const isSingleLine = (s: unknown, max: number): s is string => typeof s == 'string' && s.length <= max && !UNSAFE.test(s)

// What content may not contain: control characters other than tab and line breaks, lone surrogates, U+FFFE and U+FFFF.
// Bidi and other invisible characters stay: right-to-left text needs them.
const UNSAFE_CONTENT = /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f￾￿]|[\ud800-\udbff](?![\udc00-\udfff])|(?<![\ud800-\udbff])[\udc00-\udfff]/

/** The single-line fields of JSON Feed items that the server checks, with their longest length. */
const ITEM_TEXT: Record<string, number> = { title: 500, summary: 2000, language: 35, date_published: 64, date_modified: 64 }
const ITEM_URLS = ['url', 'external_url', 'image', 'banner_image']
const AUTHOR_FIELDS: Record<string, number> = { name: 100, url: 2048, avatar: 2048 }

/**
 * Why a JSON Feed item from an app is not acceptable, or undefined: content without control characters, single-line
 * fields within their lengths, URLs without whitespace, dates that parse, at most 10 authors and 50 tags. Other fields
 * are the app's own and kept as they are.
 */
export function itemProblem(item: Record<string, unknown>): string | undefined {
  for (const name of ['content_html', 'content_text'])
    if (item[name] != undefined && (typeof item[name] != 'string' || UNSAFE_CONTENT.test(item[name] as string)))
      return `${name} must be a string without control characters`
  for (const [name, max] of Object.entries(ITEM_TEXT))
    if (item[name] != undefined && !isSingleLine(item[name], max)) return `${name} must be a single line of at most ${max} characters`
  for (const name of ['date_published', 'date_modified'])
    if (item[name] != undefined && isNaN(Date.parse(item[name] as string))) return `${name} must be a date (RFC 3339)`
  for (const name of ITEM_URLS)
    if (item[name] != undefined && (!isSingleLine(item[name], 2048) || /\s/.test(item[name] as string))) return `${name} must be a URL of at most 2048 characters`
  const { authors, tags } = item
  if (authors != undefined) {
    if (!Array.isArray(authors) || authors.length > 10) return 'authors must be a list of at most 10 authors'
    for (const a of authors) {
      if (typeof a != 'object' || a == null || Array.isArray(a)) return 'Each author must be an object'
      for (const [name, max] of Object.entries(AUTHOR_FIELDS))
        if ((a as Record<string, unknown>)[name] != undefined && !isSingleLine((a as Record<string, unknown>)[name], max))
          return `An author's ${name} must be a single line of at most ${max} characters`
    }
  }
  if (tags != undefined && (!Array.isArray(tags) || tags.length > 50 || !tags.every(t => isSingleLine(t, 100))))
    return 'tags must be a list of at most 50 single-line tags of at most 100 characters'
}
