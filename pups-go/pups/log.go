package pups

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Transparent logging: one line per request, plus one line per event (logins, setup, authorizations, tokens,
// uploads, revocations), in data/pups.log. The owner can read it on the server page. Passwords and tokens are never
// logged; tokens appear as a fingerprint, the first 8 characters of their SHA-256 hash, which is also the start of
// their key in state.json. Lines also go to standard error unless Quiet.

// LOG_MAX_VALUE_CHARS: longer values are cut in the log.
const LOG_MAX_VALUE_CHARS = 4096

// LOG_MAX_BYTES: the log is rotated to pups.log.1 at this size.
const LOG_MAX_BYTES = 5 * 1024 * 1024

// Logger writes the log.
type Logger struct {
	mu   sync.Mutex
	File string
	// Quiet: nothing is written to standard error (tests).
	Quiet bool
	// Lines are the lines logged since the last Reset() (tests read them).
	Lines []string
	// Stderr is where lines go besides the file.
	Stderr io.Writer
}

// Log is the server's logger.
var Log = &Logger{Stderr: os.Stderr}

// L is a log line's details, in order: L{"key", value, "key", value, …}.
type L []any

func logFile(dataDir string) string {
	return dataDir + "/pups.log"
}

var plainLogValue = regexp.MustCompile(`^[\x21\x23-\x3c\x3e-\x7e]+$`)

// formatLogValue: plain printable ASCII is written as it is; everything else is JSON-quoted, with control,
// invisible and specials characters escaped, so that values from requests and fetched documents can't inject lines
// or terminal escape sequences.
func formatLogValue(v any) string {
	var s string
	switch x := v.(type) {
	case string:
		s = x
	case *string:
		s = *x
	case bool:
		s = fmt.Sprint(x)
	default:
		s = jsonEncode(v)
	}
	if len(s) > LOG_MAX_VALUE_CHARS {
		s = fmt.Sprintf("%s…(%d more bytes)", s[:LOG_MAX_VALUE_CHARS], len(s)-LOG_MAX_VALUE_CHARS)
	}
	if plainLogValue.MatchString(s) {
		return s
	}
	return escapeUnsafe(jsonEncode(scrub(s)))
}

// isNil reports whether a log value is nil or a nil pointer.
func isNil(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case *string:
		return x == nil
	case *int64:
		return x == nil
	case *int:
		return x == nil
	}
	return false
}

// Event logs an event: `<time> <event> key=value …`. details alternate keys and values; nil values are left out.
func (l *Logger) Event(event string, details ...any) {
	if len(details) == 1 {
		if list, ok := details[0].(L); ok {
			details = list
		}
	}
	now := time.Now().UTC()
	var b strings.Builder
	b.WriteString(now.Format("2006-01-02T15:04:05.000Z") + " " + event)
	for i := 0; i+1 < len(details); i += 2 {
		if v := details[i+1]; !isNil(v) {
			if p, ok := v.(*int64); ok {
				v = *p
			}
			b.WriteString(" " + escapeUnsafe(fmt.Sprint(details[i])) + "=" + formatLogValue(v))
		}
	}
	line := b.String()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.Lines = append(l.Lines, line)
	if !l.Quiet && l.Stderr != nil {
		fmt.Fprintln(l.Stderr, line)
	}
	if l.File == "" {
		return
	}
	if st, err := os.Stat(l.File); err == nil && st.Size() > LOG_MAX_BYTES {
		os.Rename(l.File, l.File+".1")
	}
	if f, err := os.OpenFile(l.File, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		f.WriteString(line + "\n")
		f.Close()
	}
}

// Reset forgets the lines logged so far.
func (l *Logger) Reset() {
	l.mu.Lock()
	l.Lines = nil
	l.mu.Unlock()
}

// Tail is the last n lines of the log.
func (l *Logger) Tail(n int) []string {
	if l.File == "" {
		return []string{}
	}
	f, err := os.Open(l.File)
	if err != nil {
		return []string{}
	}
	defer f.Close()
	st, _ := f.Stat()
	f.Seek(max(0, st.Size()-512*1024), io.SeekStart)
	data, _ := io.ReadAll(f)
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// fp is a token's fingerprint: the first 8 characters of its hash, as in state.json. Nil for nil.
func fp(token *string) *string {
	if token == nil {
		return nil
	}
	f := hashToken(*token)[:8]
	return &f
}

// fps is fp() of a token that is present.
func fps(token string) string {
	return hashToken(token)[:8]
}
