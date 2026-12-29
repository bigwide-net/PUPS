<?php

namespace Pups;

/**
 * The text of incoming posts (mentions, Feed Submissions comments): their visible text, the
 * handles in it, and excerpts. The HTML of comments is checked by commenthtml.php.
 */

/** Elements that separate words: their start and end count as whitespace in the visible text. */
const BLOCK_TAGS = ['address', 'article', 'aside', 'blockquote', 'br', 'dd', 'div', 'dl', 'dt', 'figcaption', 'figure', 'footer',
    'h1', 'h2', 'h3', 'h4', 'h5', 'h6', 'header', 'hr', 'li', 'main', 'nav', 'ol', 'p', 'pre', 'section', 'table', 'td', 'th', 'tr', 'ul'];
/** Elements whose content is never shown. */
const HIDDEN_TAGS = ['script', 'style', 'template', 'noscript', 'iframe', 'object', 'embed', 'svg', 'math', 'head', 'title', 'select', 'textarea', 'button'];

/**
 * A handle (Mentions "Handles"): `@` and a host name of at least two labels, the last one
 * starting with a letter. Before it: the start, whitespace, or punctuation other than
 * `. _ - + / @` (no e-mail addresses). After it: the end, whitespace, or punctuation other
 * than `- _ / @`, where a `.` ends the handle unless a letter or digit follows (no fediverse
 * addresses, no paths). A `/` directly between two handles separates them:
 * `@a.example/@b.example` names both.
 */
const HANDLE_HOST = '(?:[\p{L}\p{N}](?:[\p{L}\p{M}\p{N}-]*[\p{L}\p{M}\p{N}])?\.)+\p{L}(?:[\p{L}\p{M}\p{N}-]*[\p{L}\p{M}\p{N}])?';
const HANDLE_RE = '/(?:^|(?<=[\s\p{P}\p{S}]))(?<![._\-+\/@])@(' . HANDLE_HOST . '(?:\/@' . HANDLE_HOST . ')*)(?![\p{L}\p{M}\p{N}_\-\/@]|\.[\p{L}\p{N}])/u';

/** Parses an HTML fragment. Returns its body element, or null if there is nothing. */
function htmlBody(string $html): ?\DOMElement
{
    if (trim($html) === '')
        return null;
    $doc = new \DOMDocument();
    $prev = libxml_use_internal_errors(true);
    $doc->loadHTML('<?xml encoding="UTF-8"><!DOCTYPE html><html><body>' . scrub($html) . '</body></html>', LIBXML_NONET | LIBXML_NOERROR | LIBXML_NOWARNING);
    libxml_clear_errors();
    libxml_use_internal_errors($prev);
    return $doc->getElementsByTagName('body')->item(0);
}

/** Collapses whitespace and removes unsafe characters. */
function normalizeSpace(string $s): string
{
    return trim(preg_replace('/\s+/u', ' ', preg_replace('/' . UNSAFE . '/u', ' ', scrub($s))));
}

/**
 * Whether an element is fallback HTML that a received post is shown and published without, with all it
 * contains: that of feed actions (Feed Actions, `without-extension-actions`), links to the actions of the system the
 * post comes from, which are no part of the post and only that system's own. Other fallbacks stay.
 */
function isRemovedFallback(?string $className): bool
{
    return $className !== null && preg_match('/(?:^|\s)without-extension-actions(?:\s|$)/', $className) === 1;
}

/**
 * The visible text of HTML, without the fallbacks of isRemovedFallback(). `skipCode` leaves out `code`, `pre` and
 * sharing cards (`sharing-card`, another author's post), as handles there don't count (Mentions).
 */
function visibleText(string $html, bool $skipCode = false): string
{
    $body = htmlBody($html);
    if (!$body)
        return '';
    $out = '';
    $walk = function (\DOMNode $n) use (&$walk, &$out, $skipCode) {
        foreach ($n->childNodes as $c) {
            if ($c instanceof \DOMText)
                $out .= $c->data;
            elseif ($c instanceof \DOMElement) {
                $tag = strtolower($c->tagName);
                $class = $c->getAttribute('class');
                if (isRemovedFallback($class) || ($skipCode && preg_match('/(?:^|\s)sharing-card(?:\s|$)/', $class) === 1))
                    continue;
                $block = in_array($tag, BLOCK_TAGS, true);
                $out .= $block ? ' ' : '';
                if (!in_array($tag, HIDDEN_TAGS, true) && !($skipCode && ($tag === 'code' || $tag === 'pre')))
                    $walk($c);
                elseif ($skipCode)
                    $out .= ' ';
                $out .= $block ? ' ' : '';
            }
        }
    };
    $walk($body);
    return normalizeSpace($out);
}

/** A host name in the form handles are compared in: lowercase ASCII (IDNA). Null if it can't be converted. */
function asciiHost(string $host): ?string
{
    if (strlen($host) > 1000 || !isUtf8($host))
        return null;
    $host = mb_strtolower($host, 'UTF-8');
    $ascii = preg_match('/^[\x21-\x7e]+$/', $host) ? $host
        : (function_exists('idn_to_ascii') ? idn_to_ascii($host, IDNA_DEFAULT, INTL_IDNA_VARIANT_UTS46) : false);
    // Only a strict host name: accounts are stored and shown (e.g. in inbox actions), and compared with feed hosts.
    return is_string($ascii) && isHostName(strtolower($ascii)) ? strtolower($ascii) : null;
}

/** The hosts of all handles in a text, in comparable form. */
function handles(string $text): array
{
    preg_match_all(HANDLE_RE, $text, $m);
    $hosts = array_merge([], ...array_map(fn($list) => explode('/@', $list), $m[1]));
    return array_values(array_unique(array_filter(array_map(fn($h) => asciiHost($h), $hosts))));
}

/** The host of an account like `@alice.example.com`, in comparable form, or null. */
function accountHost(?string $account): ?string
{
    return is_string($account) && preg_match('/^@([^@\s\/]+)$/u', trim($account), $m) ? asciiHost($m[1]) : null;
}

/** The text in which handles are found: the title and the visible text, without code and cards. */
function handleText(array $item): string
{
    $body = $item['html'] !== null ? visibleText($item['html'], true) : normalizeSpace($item['text'] ?? $item['markdown'] ?? '');
    return trim(($item['title'] ?? '') . ' ' . $body);
}

/** The plain text of a post, for excerpts and length rules: Markdown is preferred, as in Feed Submissions. */
function plainText(array $item): string
{
    return $item['markdown'] !== null ? normalizeSpace($item['markdown'])
        : ($item['html'] !== null ? visibleText($item['html']) : normalizeSpace($item['text'] ?? ''));
}

/** Plain text as HTML paragraphs. */
function textHtml(string $text): string
{
    $paragraphs = array_filter(array_map('trim', preg_split('/\R{2,}/u', scrub($text))), fn($p) => $p !== '');
    return implode('', array_map(fn($p) => '<p>' . nl2br(h(preg_replace('/' . UNSAFE . '/u', '', $p)), false) . '</p>', $paragraphs));
}
