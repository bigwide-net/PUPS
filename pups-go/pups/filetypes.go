package pups

import (
	"strings"
)

// FileType is an entry of the fixed allowlist of RFC-6 "File types": the type a file is served with, the accepted
// upload Content-Types, and whether it is text (UTF-8, charset=utf-8).
type FileType struct {
	Served   string
	Accepted []string
	Text     bool
}

// FILE_TYPES: the extension decides the type.
var FILE_TYPES = map[string]FileType{
	"json": {"application/json", []string{"application/json", "application/feed+json"}, true},
	"xml":  {"application/xml", []string{"application/xml", "text/xml", "application/rss+xml", "application/atom+xml"}, true},
	"opml": {"text/x-opml", []string{"text/x-opml", "application/xml", "text/xml"}, true},
	"md":   {"text/markdown", []string{"text/markdown", "text/x-markdown"}, true},
	"txt":  {"text/plain", []string{"text/plain"}, true},
	"csv":  {"text/csv", []string{"text/csv"}, true},
	"vcf":  {"text/vcard", []string{"text/vcard", "text/x-vcard"}, true},
	"svg":  {"image/svg+xml", []string{"image/svg+xml"}, true},
	"png":  {"image/png", []string{"image/png"}, false},
	"jpg":  {"image/jpeg", []string{"image/jpeg"}, false},
	"jpeg": {"image/jpeg", []string{"image/jpeg"}, false},
	"gif":  {"image/gif", []string{"image/gif"}, false},
	"webp": {"image/webp", []string{"image/webp"}, false},
	"avif": {"image/avif", []string{"image/avif"}, false},
	"mp3":  {"audio/mpeg", []string{"audio/mpeg"}, false},
	"m4a":  {"audio/mp4", []string{"audio/mp4", "audio/x-m4a"}, false},
	"ogg":  {"audio/ogg", []string{"audio/ogg", "audio/opus"}, false},
	"opus": {"audio/ogg", []string{"audio/ogg", "audio/opus"}, false},
	"mp4":  {"video/mp4", []string{"video/mp4", "audio/mp4"}, false},
	"webm": {"video/webm", []string{"video/webm", "audio/webm"}, false},
}

// BLOCKED_EXTENSIONS are never accepted anywhere, in any position of the file name: web content and
// server-executable or server-config files. The allowlist already excludes them as the final extension; this list
// catches `feed.php.json`, which another web server in front might execute.
var BLOCKED_EXTENSIONS = []string{
	"html", "htm", "xhtml", "js", "mjs", "css",
	"php", "phtml", "php3", "php4", "php5", "php6", "php7", "php8", "phar", "pht", "phps", "inc",
	"jsp", "jspx", "asp", "aspx", "cgi", "pl", "py", "rb", "sh", "shtml", "htaccess", "htpasswd", "ini",
	"phtm", "php9", "fcgi", "var", "shtm", "stm", "asa", "cer",
}

func extensions(path string) []string {
	name := strings.ToLower(path[strings.LastIndex(path, "/")+1:])
	return strings.Split(name, ".")[1:]
}

// fileType is the file type for a path, or nil if its extension is not allowed.
func fileType(path string) *FileType {
	exts := extensions(path)
	if len(exts) == 0 || exts[len(exts)-1] == "" {
		return nil
	}
	for _, e := range exts {
		if contains(BLOCKED_EXTENSIONS, e) {
			return nil
		}
	}
	t, ok := FILE_TYPES[exts[len(exts)-1]]
	if !ok {
		return nil
	}
	return &t
}

// servedType is the Content-Type a file is served with.
func servedType(t *FileType) string {
	if t.Text {
		return t.Served + "; charset=utf-8"
	}
	return t.Served
}

// checkUploadType checks the extension and the upload's Content-Type. Panics 415.
func checkUploadType(path string, contentType *string) *FileType {
	t := fileType(path)
	if t == nil {
		for _, e := range extensions(path) {
			if contains(BLOCKED_EXTENSIONS, e) {
				fail(415, "unsupported_type", "Files with the extension ."+e+" are never accepted, in any position of the name")
			}
		}
		fail(415, "unsupported_type", "The file extension is not on the allowlist")
	}
	ct := ""
	if contentType != nil {
		ct = *contentType
	}
	if !contains(t.Accepted, mediaType(ct)) {
		fail(415, "unsupported_type", "Content-Type must be one of: "+strings.Join(t.Accepted, ", "))
	}
	return t
}
