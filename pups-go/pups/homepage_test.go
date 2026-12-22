package pups

// The homepage: webpup, always on, with files of the owner's own in the web root replacing webpup's, and the
// settings at /pups/homepage (adapted from pups-php's tests/homepage_test.php, where webpup is installed).

import (
	"html"
	"os"
	"regexp"
	"testing"
)

// homepagePost posts the form of the homepage page, confirmed with the password unless the form has one.
func homepagePost(a *TestApp, f F) *Res {
	for i := 0; i+1 < len(f); i += 2 {
		if f[i] == "password" {
			return a.Post("/pups/homepage", f)
		}
	}
	return a.Post("/pups/homepage", append(f, "password", PASSWORD))
}

// homepageSiteFiles are the names in the web root.
func homepageSiteFiles(t *testing.T, dir string) []string {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	out := []string{}
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func homepageJSON(a *TestApp, target string) any {
	return a.Get(target).JSON()
}

// homepage: webpup is the homepage from the start, served from the build embedded in pups-go
func TestHomepageDefault(t *testing.T) {
	a := newApp(t)
	home := a.Get("/")
	eq(t, []any{home.Status, home.Header("content-type"), home.Header("content-security-policy")}, []any{200, "text/html; charset=utf-8", ""})
	includes(t, home.Text, WEBPUP_GENERATOR)
	eq(t, a.Get("/p/feed/photos/archive/3").Text, home.Text, "pretty URLs serve index.html")
	eq(t, a.Get("/index.html").Text, home.Text)
	js := a.Get("/webpups.js")
	eq(t, js.Header("content-type"), "text/javascript; charset=utf-8")
	ok(t, js.Text == string(webpupFile("webpups.js")), "webpup's own webpups.js")
	eq(t, a.Get("/webpup-themes/paper.css").Status, 200)
	eq(t, a.Get("/webpup-themes/index.json").Header("content-type"), "application/json; charset=utf-8")
	eq(t, a.Get("/theme.css").Status, 200, "webpup's empty theme.css")
	eq(t, homepageJSON(a, "/webpup-config.json"), obj{"settings-url": "/pups/homepage", "owner-link": "/pups/"})
	badge := a.Get("/pups-badge.png")
	eq(t, []any{badge.Status, badge.Header("content-type")}, []any{200, "image/png"})
	ok(t, badge.Text == string(webpupFile("pups-badge.png")), "the badge")
	eq(t, a.Get("/", H{"if-none-match": home.Header("etag")}).Status, 304)
	eq(t, a.Get("/webpup-themes/../index.html").Status, 404)
	start := a.Get("/pups/")
	eq(t, []any{start.Status, start.Header("access-control-allow-origin")}, []any{200, ""})
	includes(t, start.Text, `Your homepage is <a href="/">webpup</a>`)
	includes(t, a.Get("/pups/apps").Text, `<a href="/pups/homepage">Homepage</a>`)
	eq(t, homepageSiteFiles(t, a.Config.SiteDir), []string{}, "nothing is copied")
}

// homepage: the page needs the owner, and lists the themes with their thumbnails
func TestHomepagePage(t *testing.T) {
	a := newApp(t)
	locked := a.Get("/pups/homepage")
	notContains(t, locked.Text, `name="theme"`)
	eq(t, homepagePost(a, F{"password", "wrong"}).Status, 401)
	page := homepagePost(a, F{"show", "1"}).Text
	includes(t, page, `<input type="radio" name="theme" value="default" checked>`)
	includes(t, page, `<input type="radio" name="theme" value="night">`)
	includes(t, page, `<img src="/pups/assets/themes/night.jpg"`)
	includes(t, page, `<input type="checkbox" name="theme_selector" value="1">`)
	includes(t, page, `<button type="submit" name="webpup" value="save">Save</button>`)
	notContains(t, page, "Remove webpup")
	notContains(t, page, "Install webpup")
	includes(t, page, "<h2>Your own files</h2>")
	includes(t, page, "<code>"+ORIGIN+"/p/{feed}/post/{index}</code>")
	jpg := a.Get("/pups/assets/themes/night.jpg")
	eq(t, []any{jpg.Status, jpg.Header("content-type")}, []any{200, "image/jpeg"})
	eq(t, a.Get("/pups/assets/themes/..%2Fnight.jpg").Status, 404)
}

// homepage: the theme, the theme browser and the badge are saved into theme.css and webpup-config.json
func TestHomepageSettings(t *testing.T) {
	a := newApp(t)
	site := a.Config.SiteDir
	includes(t, homepagePost(a, F{"webpup", "save", "theme", "night", "theme_selector", "1", "pups_badge", "1"}).Text, "Saved.")
	includes(t, readFileOr(site+"/theme.css", ""), "/* webpup theme: night.")
	includes(t, a.Get("/theme.css").Text, string(webpupFile("webpup-themes/night.css")))
	eq(t, homepageJSON(a, "/webpup-config.json"), obj{"theme-selector": true, "pups-badge": true, "settings-url": "/pups/homepage", "owner-link": "/pups/"})
	eq(t, homepageSiteFiles(t, site), []string{"theme.css", "webpup-config.json"}, "only the settings")

	settings := homepagePost(a, F{"show", "1"}).Text
	includes(t, settings, `<input type="radio" name="theme" value="night" checked>`)
	includes(t, settings, `<input type="checkbox" name="theme_selector" value="1" checked>`)
	includes(t, settings, `<input type="checkbox" name="pups_badge" value="1" checked>`)

	// The default look; settings the owner added to the config stay.
	os.WriteFile(site+"/webpup-config.json", []byte(`{"theme-selector": true, "embeds": "consent"}`), 0o644)
	includes(t, homepagePost(a, F{"webpup", "save", "theme", "default"}).Text, "Saved.")
	ok(t, !fileExists(site+"/theme.css"), "webpup's own theme.css again")
	eq(t, a.Get("/theme.css").Text, string(webpupFile("theme.css")))
	eq(t, homepageJSON(a, "/webpup-config.json"), obj{"theme-selector": false, "pups-badge": false, "embeds": "consent", "settings-url": "/pups/homepage", "owner-link": "/pups/"})
	eq(t, homepagePost(a, F{"webpup", "save", "theme", "../config"}).Status, 400, "only listed themes")
	eq(t, homepagePost(a, F{"webpup", "save", "theme", "custom"}).Status, 400, "custom only with a theme.css of the owner's")
}

// homepage: files of the owner's own in the web root replace webpup's; without them, webpup's are back
func TestHomepageOwnFiles(t *testing.T) {
	a := newApp(t, TestOpts{Config: map[string]any{"webpup_owner_link": false}})
	site := a.Config.SiteDir
	os.WriteFile(site+"/webpups.js", []byte("/* my webpup */"), 0o644)
	os.MkdirAll(site+"/webpup-themes", 0o755)
	os.WriteFile(site+"/webpup-themes/mine.css", []byte("body { color: blue; }"), 0o644)
	os.WriteFile(site+"/theme.css", []byte("body { color: red; }"), 0o644)
	eq(t, a.Get("/webpups.js").Text, "/* my webpup */")
	eq(t, a.Get("/webpup-themes/mine.css").Text, "body { color: blue; }")
	eq(t, a.Get("/theme.css").Text, "body { color: red; }")
	eq(t, a.Get("/webpup-themes/paper.css").Status, 200, "webpup's other themes stay")
	page := homepagePost(a, F{"show", "1"}).Text
	includes(t, page, `<input type="radio" name="theme" value="custom" checked>`)
	homepagePost(a, F{"webpup", "save", "theme", "custom"})
	eq(t, readFileOr(site+"/theme.css", ""), "body { color: red; }", "a theme of the owner's own stays")
	eq(t, homepageJSON(a, "/webpup-config.json"), obj{"theme-selector": false, "pups-badge": false, "settings-url": "/pups/homepage"})
	os.Remove(site + "/webpups.js")
	ok(t, a.Get("/webpups.js").Text == string(webpupFile("webpups.js")), "webpup's own again")
	// No way out of the web root.
	outside := t.TempDir() + "/secret.css"
	os.WriteFile(outside, []byte("secret"), 0o644)
	os.Remove(site + "/webpup-themes/mine.css")
	os.Symlink(outside, site+"/webpup-themes/mine.css")
	eq(t, a.Get("/webpup-themes/mine.css").Status, 404)
}

// homepage: an index.html of the owner is served at / instead of webpup, and never replaced
func TestHomepageOwnIndex(t *testing.T) {
	a := newApp(t)
	site := a.Config.SiteDir
	prop := POST_URL_TEMPLATE_PROP
	a.Get("/")
	os.WriteFile(site+"/index.html", []byte("<h1>My site</h1>"), 0o644)
	eq(t, a.Get("/").Text, "<h1>My site</h1>")
	_, set := asObj(asObj(homepageJSON(a, "/.well-known/host-meta.json"))["properties"])[prop]
	ok(t, !set, "no post pages without webpup")
	eq(t, a.Get("/p/about").Status, 404, "pretty URLs are webpup's")
	eq(t, a.Get("/webpup-config.json").Status, 404)
	includes(t, a.Get("/pups/").Text, "Your homepage is your own")
	page := homepagePost(a, F{"webpup", "save", "theme", "night"}).Text
	includes(t, page, "To use webpup again, remove or rename that file.")
	eq(t, homepageSiteFiles(t, site), []string{"index.html"}, "nothing saved")
	os.Remove(site + "/index.html")
	includes(t, a.Get("/").Text, WEBPUP_GENERATOR)
	eq(t, asObj(asObj(homepageJSON(a, "/.well-known/host-meta.json"))["properties"])[prop], ORIGIN+"/p/{feed}/post/{index}")
}

// homepage: not in a folder installation, where / forwards to the owner pages of the folder
func TestHomepageFolder(t *testing.T) {
	a := newApp(t, TestOpts{Config: map[string]any{"base_path": "/pups"}})
	eq(t, a.Get("/pups").Header("location"), "/pups/pups/")
	includes(t, a.Get("/pups/pups/").Text, "Your apps")
	notContains(t, a.Get("/pups/pups/").Text, "Your homepage")
	page := a.Post("/pups/pups/homepage", F{"webpup", "save", "theme", "night", "password", PASSWORD}).Text
	includes(t, page, "webpup needs PUPS at the domain root")
	eq(t, homepageSiteFiles(t, a.Config.SiteDir), []string{})
}

// homepage: named at the end of the setup
func TestHomepageWelcome(t *testing.T) {
	a := newApp(t, TestOpts{NoOwner: true})
	res := a.Post("/pups/setup", F{"step", "secret", "secret", SETUP_SECRET})
	res = a.Post("/pups/setup", F{"setup", hidden(t, res.Text, "setup"), "new_password", PASSWORD, "new_password2", PASSWORD})
	includes(t, res.Text, `data-discovery="`+ORIGIN+`/.well-known/host-meta.json"`)
	includes(t, res.Text, "<h2>Your homepage</h2>")
	includes(t, res.Text, `Your homepage is <a href="/">webpup</a>`)
	notContains(t, res.Text, "Would you like a homepage?")
	eq(t, a.Post("/pups/setup", F{"step", "homepage"}).Status, 404, "setup is over")
}

// homepage: webpup declares its post URLs in host-meta.json, which apps can't change
func TestHomepagePostUrlTemplate(t *testing.T) {
	a := newApp(t)
	prop := POST_URL_TEMPLATE_PROP
	doc := asObj(homepageJSON(a, "/.well-known/host-meta.json"))
	eq(t, asObj(doc["properties"])[prop], ORIGIN+"/p/{feed}/post/{index}")
	eq(t, asObj(asList(doc["links"])[0])["href"], ORIGIN+"/personal-storage.json", "the PUPS link stays")
	// The template's URLs are webpup's post pages.
	includes(t, a.Get("/p/feed/post/12").Text, WEBPUP_GENERATOR)
	includes(t, a.Get("/p/feed/photos/post/0").Text, WEBPUP_GENERATOR)

	c := a.RegisterClient("app.example")
	tok := str(a.Connect(c, "write:/feed.json write:/feed/ write:/.well-known/about.md")["access_token"])
	eq(t, a.HostMeta(tok, obj{"action": "set-property", "property": prop, "value": "https://evil.example/{index}"}).Status, 403)
}

// homepage: set once; a post URL template the owner set later stays, also when webpup is replaced
func TestHomepageKeepsOwnTemplate(t *testing.T) {
	a := newApp(t)
	prop := POST_URL_TEMPLATE_PROP
	doc := asObj(homepageJSON(a, "/.well-known/host-meta.json"))
	asObj(doc["properties"])[prop] = "https://blog.example/{feed}/{index}.html"
	os.MkdirAll(a.Config.DataDir+"/files/.well-known", 0o755)
	os.WriteFile(a.Config.DataDir+"/files/.well-known/host-meta.json", []byte(jsonEncode(doc)), 0o644)
	eq(t, asObj(asObj(homepageJSON(a, "/.well-known/host-meta.json"))["properties"])[prop], "https://blog.example/{feed}/{index}.html", "not set again")
	os.WriteFile(a.Config.SiteDir+"/index.html", []byte("<h1>My site</h1>"), 0o644)
	eq(t, asObj(asObj(homepageJSON(a, "/.well-known/host-meta.json"))["properties"])[prop], "https://blog.example/{feed}/{index}.html")
}

// homepage: index.html links the Markdown file of the URL, for Markdown browsers like bonBon
func TestHomepageMarkdownTwin(t *testing.T) {
	a := newApp(t)
	linkRe := regexp.MustCompile(`<link rel="alternate" type="text/markdown" href="([^"]*)">`)
	twin := func(url string) any {
		if m := linkRe.FindStringSubmatch(a.Get(url).Text); m != nil {
			return html.UnescapeString(m[1])
		}
		return nil
	}
	eq(t, twin("/"), nil, "no home page: the feed")
	eq(t, twin("/p/md/docs/%C3%9Cber%20uns.md"), ORIGIN+"/docs/%C3%9Cber%20uns.md")
	eq(t, twin("/index.html?show=md&path=/docs/intro.md"), ORIGIN+"/docs/intro.md")
	for _, url := range []string{"/p/md/docs/x.html", "/p/md//evil.example/x.md", "/index.html?show=md&path=x.md", "/p/about", "/index.html?show=about"} {
		eq(t, twin(url), nil, url)
	}

	// The page marked as the home page in host-meta.json...
	pages := "https://bigwide.net/ns/pages"
	mark := "https://bigwide.net/ns/webpup-homepage"
	hostMeta := a.Config.DataDir + "/files/.well-known/host-meta.json"
	os.MkdirAll(a.Config.DataDir+"/files/.well-known", 0o755)
	doc := asObj(homepageJSON(a, "/.well-known/host-meta.json"))
	links := append(asList(doc["links"]), obj{"rel": pages, "href": ORIGIN + "/pups/pages/now.md"},
		obj{"rel": pages, "href": ORIGIN + "/pups/pages/welcome.md", "properties": obj{mark: "true"}})
	doc["links"] = links
	os.WriteFile(hostMeta, []byte(jsonEncode(doc)), 0o644)
	eq(t, twin("/"), ORIGIN+"/pups/pages/welcome.md")
	eq(t, twin("/index.html"), ORIGIN+"/pups/pages/welcome.md")
	eq(t, twin("/?show=about"), nil)
	// Links with the former rel count too, in one list with the others.
	legacy := obj{}
	for k, v := range doc {
		legacy[k] = v
	}
	legacy["links"] = append([]any{obj{"rel": "https://bigwide.net/ns/webpup-pages", "href": ORIGIN + "/pups/pages/old.md", "properties": obj{mark: "true"}}}, links...)
	os.WriteFile(hostMeta, []byte(jsonEncode(legacy)), 0o644)
	eq(t, twin("/"), ORIGIN+"/pups/pages/old.md")
	// ...unless webpup-config.json names another.
	os.WriteFile(a.Config.SiteDir+"/webpup-config.json", []byte(`{"homepage": "/index.md"}`), 0o644)
	eq(t, twin("/"), ORIGIN+"/index.md")
	eq(t, asObj(homepageJSON(a, "/webpup-config.json"))["homepage"], "/index.md")
	ok(t, a.Get("/").Header("etag") != a.Get("/p/md/a.md").Header("etag"), "each its own ETag")
}
