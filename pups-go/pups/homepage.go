package pups

// The homepage of the domain: webpup (the single-page website of a PUPS domain), always on, served at / and /p/*
// from the build embedded in pups-go (webpupFS()). pups-go owns its domain, so there is nothing to install: every
// file of webpup can be replaced by one of the same name in the web root (c.SiteDir), which takes precedence, and an
// index.html of the owner's own there replaces webpup altogether. /pups/homepage writes only the two files that
// hold the settings: theme.css (the theme) and webpup-config.json (theme browser, badge). Files the owner didn't
// replace always come from the running version, so updating pups-go updates webpup. Only for installations at the
// domain root: webpup loads its files and the feeds from there.

import (
	"crypto/sha1"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// WEBPUP_GENERATOR is the line webpup's index.html carries; it tells webpup's index.html from the owner's own.
const WEBPUP_GENERATOR = `<meta name="generator" content="webpup">`

// POST_URL_TEMPLATE_PROP is the site property that tells apps the URL of a post's page (PUPS "Site properties",
// PUPS Feeds items).
const POST_URL_TEMPLATE_PROP = "https://bigwide.net/ns/post-url-template"

// WEBPUP_HOMEPAGE_PROP is the page link property that makes a page the site's home page (PUPS "Pages").
const WEBPUP_HOMEPAGE_PROP = "https://bigwide.net/ns/webpup-homepage"

// WEBPUP_ASSETS are webpup's files besides index.html, the themes and the config, served as they are.
var WEBPUP_ASSETS = map[string]string{"/webpups.js": "text/javascript", "/webpup.css": "text/css", "/theme.css": "text/css", "/pups-badge.png": "image/png"}

var (
	themeIdRe     = regexp.MustCompile(`^[a-z0-9-]+$`)
	themeMarkerRe = regexp.MustCompile(`^/\* webpup theme: ([a-z0-9-]+)\.`)
	themeFileRe   = regexp.MustCompile(`^/webpup-themes/([a-z0-9-]+\.(css|jpg)|index\.json)$`)
	headEndRe     = regexp.MustCompile(`(?i)</head>`)
	markdownExtRe = regexp.MustCompile(`(?i)\.(md|markdown)$`)
	markdownBadRe = regexp.MustCompile(`[\x00-\x1f\x7f\\?#]`)
)

// webpupFile is a file of the embedded webpup build, e.g. "webpups.js".
func webpupFile(name string) []byte {
	b, err := fs.ReadFile(webpupFS(), name)
	if err != nil {
		runtimeError("webpup's %s is missing: run go generate ./...", name)
	}
	return b
}

// homepageKind is what the domain root has: "webpup", "own" (an index.html of the owner's own in the web root), or
// "" (a folder installation, which has no homepage).
func homepageKind(c *Config) string {
	if c.BasePath != "" {
		return ""
	}
	if index := ownSiteFile(c, "index.html"); index != nil && !strings.Contains(*index, WEBPUP_GENERATOR) {
		return "own"
	}
	return "webpup"
}

// ownSiteFile is a regular file of the web root that replaces webpup's of that name, or nil. Symbolic links count
// only if they stay in the web root.
func ownSiteFile(c *Config, name string) *string {
	if c.SiteDir == "" {
		return nil
	}
	p := c.SiteDir + "/" + name
	real, err := filepath.EvalSymlinks(p)
	root, err2 := filepath.EvalSymlinks(c.SiteDir)
	if err != nil || err2 != nil || !strings.HasPrefix(real, root+string(filepath.Separator)) || !isFile(real) {
		return nil
	}
	return readFile(real)
}

// siteBytes is a file of webpup as the domain serves it: the owner's file of that name in the web root, else
// webpup's own; nil if neither exists.
func siteBytes(c *Config, name string) *string {
	if own := ownSiteFile(c, name); own != nil {
		return own
	}
	b, err := fs.ReadFile(webpupFS(), name)
	if err != nil {
		return nil
	}
	s := string(b)
	return &s
}

// WebpupTheme is a theme that comes with webpup.
type WebpupTheme struct {
	ID          string
	Title       string
	Description string
}

// webpupThemes are the themes that come with webpup, in the order of its index.json.
func webpupThemes() []WebpupTheme {
	b, err := fs.ReadFile(webpupFS(), "webpup-themes/index.json")
	if err != nil {
		return []WebpupTheme{}
	}
	v, _ := jsonDecode(b)
	out := []WebpupTheme{}
	for _, x := range asList(asObj(v)["themes"]) {
		t := asObj(x)
		id, isId := t["id"].(string)
		title, isTitle := t["title"].(string)
		if isId && themeIdRe.MatchString(id) && isTitle {
			out = append(out, WebpupTheme{id, title, str(t["description"])})
		}
	}
	return out
}

// isWebpupTheme reports whether webpup comes with the theme id.
func isWebpupTheme(id string) bool {
	for _, t := range webpupThemes() {
		if t.ID == id {
			return true
		}
	}
	return false
}

// themeMarker is the first line of a theme.css written by PUPS, which names the theme.
func themeMarker(c *Config, id string) string {
	return "/* webpup theme: " + id + ". Installed by PUPS; choose another one at " + c.Base + "/pups/homepage */\n"
}

// installedTheme is the theme in use: a theme's id, "default" (no theme.css of the owner's), or "custom" (a theme.css
// that PUPS didn't write).
func installedTheme(c *Config) string {
	css := ownSiteFile(c, "theme.css")
	if css == nil || strings.TrimSpace(*css) == "" {
		return "default"
	}
	if m := themeMarkerRe.FindStringSubmatch(*css); m != nil {
		return m[1]
	}
	return "custom"
}

// installedWebpupConfig is webpup-config.json as the web root has it (or webpup's own), without the keys PUPS adds
// when it serves the file.
func installedWebpupConfig(c *Config) obj {
	v, _ := jsonDecodeString(readFileOr(c.SiteDir+"/webpup-config.json", "{}"))
	config := asObj(v)
	if config == nil {
		return obj{}
	}
	delete(config, "owner-link")
	delete(config, "settings-url")
	return config
}

// writeSiteFile writes a file of the web root atomically. Panics with a RuntimeError.
func writeSiteFile(path string, data []byte) {
	if os.MkdirAll(filepath.Dir(path), 0o755) != nil {
		runtimeError("Could not create %s", filepath.Dir(path))
	}
	tmp := path + ".pups-tmp"
	if os.WriteFile(tmp, data, 0o644) != nil || os.Rename(tmp, path) != nil {
		os.Remove(tmp)
		runtimeError("Could not write %s", path)
	}
}

// saveWebpupSettings writes the theme (into theme.css; "default" removes it, "custom" keeps the owner's), and the
// theme browser and badge (into webpup-config.json, keeping the owner's other settings there).
func saveWebpupSettings(c *Config, theme string, themeSelector, badge bool) {
	switch theme {
	case "custom":
	case "default":
		os.Remove(c.SiteDir + "/theme.css")
	default:
		writeSiteFile(c.SiteDir+"/theme.css", append([]byte(themeMarker(c, theme)), webpupFile("webpup-themes/"+theme+".css")...))
	}
	config := installedWebpupConfig(c)
	config["theme-selector"], config["pups-badge"] = themeSelector, badge
	writeSiteFile(c.SiteDir+"/webpup-config.json", []byte(jsonPretty(config)+"\n"))
}

// WEBPUP_TEMPLATE_MARKER, in the data directory, notes that PUPS set webpup's post URL template in host-meta.json.
const WEBPUP_TEMPLATE_MARKER = "/webpup-template.txt"

// ensurePostUrlTemplate declares webpup's post pages in a stored host-meta.json (setPostUrlTemplate()) the first
// time webpup is the homepage, and removes them when an index.html of the owner's own replaced it. Without a stored
// file, the generated one contains them while webpup is the homepage (defaultHostMeta()). Runs on every request: a
// marker in the data directory says whether it is set, so host-meta.json is only read when that changes. If the
// owner changes the property later, that stays.
func ensurePostUrlTemplate(ctx *Ctx) {
	c := ctx.Config
	if c.BasePath != "" {
		return
	}
	marker := c.DataDir + WEBPUP_TEMPLATE_MARKER
	webpup, set := homepageKind(c) == "webpup", fileExists(marker)
	if webpup == set {
		return
	}
	if e := try[error](func() {
		template := webpupPostUrlTemplate(c)
		modifyHostMeta(ctx, func(doc obj) bool {
			props := asObj(doc["properties"])
			current, isString := props[POST_URL_TEMPLATE_PROP].(string)
			if webpup && isString || !webpup && !(isString && current == template) {
				return false
			}
			if props == nil {
				props = obj{}
				doc["properties"] = props
			}
			if webpup {
				props[POST_URL_TEMPLATE_PROP] = template
			} else {
				delete(props, POST_URL_TEMPLATE_PROP)
			}
			return true
		}, false)
		if webpup {
			writeAtomic(marker, "set\n")
		} else {
			os.Remove(marker)
		}
	}); e != nil {
		Log.Event("host-meta.post-url-template-failed", "error", e.Error())
	}
}

// webpupPostUrlTemplate is webpup's post pages: /p/feed/post/12, /p/feed/photos/post/12.
func webpupPostUrlTemplate(c *Config) string {
	return c.Origin + "/p/{feed}/post/{index}"
}

// siteFileResponse is a file of the domain root, revalidated on every use (webpup's files have fixed names).
func siteFileResponse(req *Request, typ string, body string) *Response {
	sum := sha1.Sum([]byte(body))
	etag := `"` + hex.EncodeToString(sum[:])[:16] + `"`
	if !strings.HasPrefix(typ, "image/") {
		typ += "; charset=utf-8"
	}
	headers := H{"Content-Type": typ, "Cache-Control": "no-cache", "ETag": etag, "X-Content-Type-Options": "nosniff"}
	if inm := reqHeader(req, "if-none-match"); inm != nil && *inm == etag {
		return newResponse(304, headers, "")
	}
	return newResponse(200, headers, body)
}

// homepageRoute is GET / and webpup's URLs. / serves webpup, or the owner's own index.html; in a folder installation
// it forwards to the owner pages. The rest is webpup's,
// unless the owner's own index.html replaced it: index.html for /p/* (webpup's pretty URLs), its files (the owner's
// of the same name in the web root, else webpup's own), and webpup-config.json with the links PUPS adds. Nil if the
// request is none of these.
func homepageRoute(req *Request, rel string, ctx *Ctx) *Response {
	c := ctx.Config
	kind := homepageKind(c)
	if rel == "/" && kind == "" {
		return seeOther(c.Path("/pups/"))
	}
	if rel == "/" && kind == "own" {
		return siteFileResponse(req, "text/html", *ownSiteFile(c, "index.html"))
	}
	_, asset := WEBPUP_ASSETS[rel]
	theme := themeFileRe.MatchString(rel)
	if !(rel == "/" || rel == "/index.html" || strings.HasPrefix(rel, "/p/") || asset || rel == "/webpup-config.json" || theme) || kind != "webpup" {
		return nil
	}
	switch {
	case rel == "/webpup-config.json":
		config := installedWebpupConfig(c)
		config["settings-url"] = c.Path("/pups/homepage")
		if c.WebpupOwnerLink {
			config["owner-link"] = c.Path("/pups/")
		}
		return siteFileResponse(req, "application/json", jsonPretty(config)+"\n")
	case theme:
		body := siteBytes(c, rel[1:])
		if body == nil {
			return nil
		}
		typ := "application/json"
		switch {
		case strings.HasSuffix(rel, ".jpg"):
			typ = "image/jpeg"
		case strings.HasSuffix(rel, ".css"):
			typ = "text/css"
		}
		return siteFileResponse(req, typ, *body)
	case asset:
		body := siteBytes(c, rel[1:])
		if body == nil {
			return nil
		}
		return siteFileResponse(req, WEBPUP_ASSETS[rel], *body)
	}
	return webpupIndex(req, rel, ctx)
}

// webpupIndex is webpup's index.html, with a link to the Markdown file that the URL shows, if any:
// <link rel="alternate" type="text/markdown" href="…">. Markdown browsers like bonBon (github.com/scripting/bonBon),
// which don't run webpup's script, show that file instead.
func webpupIndex(req *Request, rel string, ctx *Ctx) *Response {
	html := *siteBytes(ctx.Config, "index.html")
	if twin := markdownTwin(req, rel, ctx); twin != nil {
		if loc := headEndRe.FindStringIndex(html); loc != nil {
			html = html[:loc[0]] + `<link rel="alternate" type="text/markdown" href="` + h(*twin) + "\">\n" + html[loc[0]:]
		}
	}
	return siteFileResponse(req, "text/html", html)
}

// isSiteAbsolute: a path that starts with a single / (not //, not /\).
func isSiteAbsolute(p string) bool {
	return strings.HasPrefix(p, "/") && !(len(p) > 1 && (p[1] == '/' || p[1] == '\\'))
}

// isMarkdownPath: a path of a Markdown file of the site, as webpup shows them: absolute, .md or .markdown, no dot
// segments, and (stricter than pups-php) no invisible or specials characters either.
func isMarkdownPath(path *string) bool {
	if path == nil {
		return false
	}
	p := *path
	return isSiteAbsolute(p) && markdownExtRe.MatchString(p) && isUtf8(p) && !markdownBadRe.MatchString(p) && !hasUnsafeChars(p) &&
		!contains(strings.Split(p, "/"), ".") && !contains(strings.Split(p, "/"), "..")
}

// markdownTwin is the URL of the Markdown file that a webpup URL shows, or nil: for / (and /index.html without
// ?show), the home page, i.e. webpup-config.json's homepage, else the page link marked with WEBPUP_HOMEPAGE_PROP in
// host-meta.json; for /p/md/<path> (?show=md&path=<path>), that file.
func markdownTwin(req *Request, rel string, ctx *Ctx) *string {
	c := ctx.Config
	q := req.Query()
	show := field(q, "show")
	var path *string
	switch {
	case strings.HasPrefix(rel, "/p/md/"):
		p := rawurldecode(rel[5:])
		path = &p
	case rel == "/index.html" && show != nil && *show == "md":
		p := fieldValue(q, "path", 512)
		path = &p
	case (rel == "/" || rel == "/index.html" || rel == "/p/") && show == nil:
	default:
		return nil
	}
	if path != nil {
		if !isMarkdownPath(path) {
			return nil
		}
		u := c.Origin + encodePath(*path)
		return &u
	}
	// The owner's own file and host-meta.json, which apps write: URLs only without spaces or unsafe characters.
	if configured, ok := installedWebpupConfig(c)["homepage"].(string); ok {
		if !isSiteAbsolute(configured) || !isCleanUrlString(configured) {
			return nil
		}
		u := c.Origin + configured
		return &u
	}
	// currentHostMeta() is the stored document, or the default (without pages); an invalid one has no links.
	for _, l := range asList(currentHostMeta(ctx).Doc["links"]) {
		link := asObj(l)
		mark, isMark := asObj(link["properties"])[WEBPUP_HOMEPAGE_PROP].(string)
		href, isHref := link["href"].(string)
		if link != nil && currentRel(str(link["rel"])) == PAGES_REL && isHref && isMark && strings.ToLower(strings.TrimSpace(mark)) == "true" {
			if !strings.HasPrefix(href, c.Origin+"/") || !isCleanUrlString(href) {
				return nil
			}
			return &href
		}
	}
	return nil
}

// themeThumbnail is /pups/assets/themes/<id>.jpg: the theme thumbnails for the homepage page.
func themeThumbnail(name string) *Response {
	if !themeIdRe.MatchString(name) {
		return nil
	}
	b, err := fs.ReadFile(webpupFS(), "webpup-themes/"+name+".jpg")
	if err != nil {
		return nil
	}
	return newResponse(200, H{"Content-Type": "image/jpeg", "Cache-Control": "public, max-age=86400", "X-Content-Type-Options": "nosniff"}, string(b))
}

// homepageSummary is a line about the homepage, for the start page and the end of the setup.
func homepageSummary(c *Config) string {
	switch homepageKind(c) {
	case "webpup":
		return `<p>Your homepage is <a href="/">webpup</a>. <a href="` + h(c.Path("/pups/homepage")) + `">Change its theme</a>.</p>`
	case "own":
		return `<p>Your homepage is your own <a href="/"><code>index.html</code></a>.</p>`
	}
	return ""
}

// --- /pups/homepage ---------------------------------------------------------------------------

func homepageEndpoint(req *Request, ctx *Ctx) *Response {
	c := ctx.Config
	return htmlErrors(c, func() *Response {
		form := requestForm(req)
		save := fieldValue(form, "webpup") == "save"
		action := "view homepage page"
		if save {
			action = "change webpup settings"
		}
		form, res := guardOwner(req, ctx, "Homepage", "Confirm that you are the owner of <strong>"+h(c.Host)+"</strong> to change the homepage of your domain.",
			"/pups/homepage", action, func(err string) *Response { return homepagePage(ctx, "", err) })
		if res != nil {
			return res
		}
		if !save || homepageKind(c) != "webpup" {
			return homepagePage(ctx, "", "")
		}
		theme := fieldValue(form, "theme")
		if !(isWebpupTheme(theme) || theme == "default" || theme == "custom" && installedTheme(c) == "custom") {
			return homepagePage(ctx, "", "Choose a theme.")
		}
		selector := fieldValue(form, "theme_selector") == "1"
		badge := fieldValue(form, "pups_badge") == "1"
		saveWebpupSettings(c, theme, selector, badge)
		Log.Event("webpup.settings", "theme", theme, "themeSelector", selector, "pupsBadge", badge)
		return homepagePage(ctx, "Saved.", "")
	})
}

// homepagePage is the homepage page; message and errMsg are "" for none.
func homepagePage(ctx *Ctx, message, errMsg string) *Response {
	c := ctx.Config
	kind := homepageKind(c)
	intro := `<p>webpup is the homepage of your domain. It shows your profile, your posts and your pages: the files your apps write
through PUPS, like your feeds, <code>about.md</code> and <code>contact.vcf</code>. It runs in your visitors’ browsers, and changes
when your apps change these files.</p>`
	opts := PageOpts{Nav: nav(c, "/pups/homepage"), Status: 200}
	if errMsg != "" {
		opts.Status = 400
	}
	if kind == "" {
		return page(c, "Homepage", "<h1>Homepage</h1>\n"+intro+"\n<p role=\"note\">webpup needs PUPS at the domain root, and this one is installed in "+
			"<code>"+h(c.BasePath)+"/</code>.</p>", opts)
	}
	if kind == "own" {
		return page(c, "Homepage", "<h1>Homepage</h1>\n"+status(message)+"\n"+intro+"\n<p>Your domain has its own homepage instead, <code>"+
			h(c.SiteDir+"/index.html")+"</code>. To use webpup again, remove or rename that file.</p>", opts)
	}

	current := installedTheme(c)
	config := installedWebpupConfig(c)
	selector, badge := config["theme-selector"] == true, config["pups-badge"] == true
	themes := append([]WebpupTheme{{"default", "Default", "webpup’s own look, light or dark like the visitor’s system"}}, webpupThemes()...)
	radio := func(id, title, description string, image bool) string {
		img := ""
		if image {
			img = `<img src="` + h(c.Path("/pups/assets/themes/"+id+".jpg")) + `" alt="" width="100" height="70"> `
		}
		chk := ""
		if id == current {
			chk = " checked"
		}
		return `<label><input type="radio" name="theme" value="` + h(id) + `"` + chk + `> ` + img +
			`<span><strong>` + h(title) + `</strong><br><small>` + h(description) + `</small></span></label>`
	}
	var choices []string
	if current == "custom" {
		choices = append(choices, radio("custom", "Your own theme.css", "Keep the theme.css in "+filepath.Clean(c.SiteDir)+" as it is", false))
	}
	for _, t := range themes {
		choices = append(choices, radio(t.ID, t.Title, t.Description, true))
	}
	return page(c, "Homepage", `<h1>Homepage</h1>
`+status(message)+alert(errMsg)+"\n"+intro+`
<p>Every post has a page of its own on <a href="/">`+h(c.Host)+`</a>, and apps that write your feeds link new posts to it:
<code>host-meta.json</code> tells them the address, <code>`+h(webpupPostUrlTemplate(c))+`</code>.</p>
<form method="post" data-session>
<fieldset>
<legend>Theme</legend>
`+strings.Join(choices, "\n")+`
</fieldset>
<fieldset>
<legend>Theme browser</legend>
<label><input type="checkbox" name="theme_selector" value="1"`+checked(selector)+`> <span>Show all themes at the bottom of the page,
so that you and your visitors can try them</span></label>
</fieldset>
<fieldset>
<legend>Badge</legend>
<label><input type="checkbox" name="pups_badge" value="1"`+checked(badge)+`> <span>Show the “Running on PUPS” badge at the bottom of the page</span></label>
</fieldset>
`+ownerConfirm(ctx, "", "", true)+`
<p><button type="submit" name="webpup" value="save">Save</button></p>
</form>`+ownFilesSection(c), opts)
}

// ownFilesSection is how to replace webpup's files, or all of webpup, with files of the owner's own.
func ownFilesSection(c *Config) string {
	if c.SiteDir == "" {
		return ""
	}
	dir := h(filepath.Clean(c.SiteDir))
	return `
<h2>Your own files</h2>
<p>A file that you put into <code>` + dir + `</code> replaces webpup’s file of the same name: <code>theme.css</code> for a theme of
your own, <code>webpup-config.json</code> for <a href="https://github.com/bigwide-net/PUPS/tree/main/webpup">webpup’s settings</a>, or
<code>webpup.css</code>, <code>webpups.js</code> and the files in <code>webpup-themes/</code>. Delete it to get webpup’s back.
Updates of PUPS update all of webpup’s files that you didn’t replace.</p>
<p>An <code>index.html</code> of your own there replaces webpup altogether: from then on it is your homepage. Put styles and scripts
into the file itself. Images that you put into <code>` + h(c.DataDir+"/files") + `</code> are at <code>` + h(c.StorageBase) +
		`</code> followed by their name, e.g. <code>` + h(c.StorageBase+"me.jpg") + `</code>. Apps can't write these files: PUPS never accepts
HTML from apps.</p>`
}
