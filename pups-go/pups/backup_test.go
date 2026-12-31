package pups

// /pups/backup-settings: the backup links in host-meta.json (Site Profiles "Backup files"). pups-php's
// tests/backup_test.php.

import (
	"fmt"
	"testing"
)

const backupFileURL = "https://alice.github.io/backup.json"

func saveBackup(a *TestApp, password string, fields ...any) *Res {
	return a.Post("/pups/backup-settings", append(F{"password", password}, fields...))
}

func addBackup(a *TestApp, url string) *Res {
	return saveBackup(a, PASSWORD, "add_backup", "1", "backup_url", url)
}

func metaLinks(a *TestApp) []any { return asList(a.Get("/.well-known/host-meta.json").Obj()["links"]) }

// backup: the page adds and removes links to backup files, with the owner's confirmation
func TestBackupPage(t *testing.T) {
	a := newApp(t)
	before := metaLinks(a)
	includes(t, a.Get("/pups/backup-settings").Text, `<a href="/pups/backup-settings" aria-current="page">Backup</a>`)
	includes(t, a.Get("/pups/", H{}).Text, "/pups/backup-settings")
	eq(t, saveBackup(a, "wrong password!", "add_backup", "1", "backup_url", backupFileURL).Status, 401)
	eq(t, metaLinks(a), before)

	page := addBackup(a, " "+backupFileURL+" ")
	includes(t, page.Text, `name="remove_backup" value="`+backupFileURL+`"`)
	includes(t, page.Text, h(`"subject": "`+ORIGIN+`/"`))
	addBackup(a, backupFileURL)
	eq(t, metaLinks(a), append(append([]any{}, before...), obj{"rel": BACKUP_REL, "type": "application/json", "href": backupFileURL}))

	eq(t, saveBackup(a, PASSWORD, "remove_backup", backupFileURL).Status, 200)
	eq(t, metaLinks(a), before)
}

// backup: refuses addresses that can't be a backup, and more than 10
func TestBackupRefused(t *testing.T) {
	a := newApp(t)
	for _, url := range []string{"", "backup.json", "http://alice.github.io/b.json", "https://me:pw@alice.github.io/b.json", backupFileURL + "#x",
		ORIGIN + "/b.json", "https://sub.alice.pups.test/b.json"} {
		r := addBackup(a, url)
		eq(t, r.Status, 400, url)
		includes(t, r.Text, `role="alert"`)
	}
	for i := range 10 {
		eq(t, addBackup(a, fmt.Sprintf("https://b%d.example/backup.json", i)).Status, 200)
	}
	eq(t, addBackup(a, "https://b10.example/backup.json").Status, 400)
	eq(t, len(backupUrls(a.Get("/.well-known/host-meta.json").Obj())), 10)
}

// backup: redirects the profile to a new domain, and stops that
func TestBackupRedirect(t *testing.T) {
	a := newApp(t)
	redirect := func() string { return redirectProfile(a.Get("/.well-known/host-meta.json").Obj()) }
	eq(t, saveBackup(a, "wrong password!", "set_redirect", "1", "redirect_domain", "new.example").Status, 401)
	eq(t, redirect(), "")
	includes(t, saveBackup(a, PASSWORD, "set_redirect", "1", "redirect_domain", " New.example ").Text, "This profile redirects to <strong>new.example</strong>")
	eq(t, redirect(), "https://new.example/")
	// It would be a circle.
	r := saveBackup(a, PASSWORD, "add_former", "1", "former_domain", "new.example")
	eq(t, r.Status, 400)
	includes(t, r.Text, "Stop the redirect first")
	eq(t, saveBackup(a, PASSWORD, "remove_redirect", "1").Status, 200)
	eq(t, redirect(), "")
}

// backup: adds and removes former domains
func TestBackupFormerDomains(t *testing.T) {
	a := newApp(t)
	before := metaLinks(a)
	includes(t, saveBackup(a, PASSWORD, "add_former", "1", "former_domain", "https://old.example/").Text, `name="remove_former" value="https://old.example/"`)
	saveBackup(a, PASSWORD, "add_former", "1", "former_domain", "@old.example")
	eq(t, metaLinks(a), append(append([]any{}, before...), obj{"rel": FORMER_PROFILE_REL, "href": "https://old.example/"}))
	eq(t, saveBackup(a, PASSWORD, "remove_former", "https://old.example/").Status, 200)
	eq(t, metaLinks(a), before)
}

// backup: refuses what isn't another domain, and shows it again
func TestBackupMoveRefused(t *testing.T) {
	a := newApp(t)
	own := domainOf(ORIGIN)
	for _, domain := range []string{"", "example", "192.0.2.1", "https://new.example/me", "new.example:8443", "me@new.example", own, "https://www." + own + "/"} {
		for _, f := range [][2]string{{"add_former", "former_domain"}, {"set_redirect", "redirect_domain"}} {
			r := saveBackup(a, PASSWORD, f[0], "1", f[1], domain)
			eq(t, r.Status, 400, domain)
			includes(t, r.Text, `name="`+f[1]+`" value="`+domain+`"`)
		}
	}
}

// backup: adds and removes former addresses of feeds, which apps can't change
func TestBackupReplaces(t *testing.T) {
	a := newApp(t)
	feed, old, old2 := ORIGIN+"/feed.json", "https://old.example/feed.json", "http://old.example/rss?a=1"
	includes(t, saveBackup(a, PASSWORD, "show", "1").Text, "lists no feeds yet")
	tok := a.Token(a.RegisterClient("writer.example"), "write:/feed.json")
	register := func(extra obj) int {
		body := obj{"action": "add", "rel": FEED_REL, "href": feed}
		for k, v := range extra {
			body[k] = v
		}
		return a.HostMeta(tok, body).Status
	}
	link := func() obj { return feedLinks(a.Get("/.well-known/host-meta.json").Obj())[0] }
	add := func(url, to string) *Res {
		return saveBackup(a, PASSWORD, "add_replaced", "1", "replacing_feed", to, "replaced_url", url)
	}
	eq(t, register(nil), 201)
	before := link()

	eq(t, saveBackup(a, "wrong password!", "add_replaced", "1", "replacing_feed", feed, "replaced_url", old).Status, 401)
	includes(t, add(" "+old+" ", feed).Text, `name="remove_replaced" value="`+feed+" "+old+`"`)
	add(old, feed)
	add(old2, feed)
	eq(t, replacesOf(link()), []string{old, old2})

	// The app registers its feed again: the owner's entry stays.
	eq(t, register(obj{"titles": obj{"default": "Blog"}}), 201)
	eq(t, feedTitle(link()), "Blog")
	eq(t, replacesOf(link()), []string{old, old2})
	eq(t, register(obj{"properties": obj{REPLACES_PROP: "https://evil.example/"}}), 403)

	for _, url := range []string{"", "feed.json", "old.example/feed.json", "ftp://old.example/x", "https://me:pw@old.example/x", old + "#x", ORIGIN + "/old.json"} {
		r := add(url, feed)
		eq(t, r.Status, 400, url)
		includes(t, r.Text, `name="replaced_url" value="`+url+`"`)
	}
	eq(t, add(old, ORIGIN+"/feed/other.json").Status, 400)

	for _, url := range []string{old, old2} {
		eq(t, saveBackup(a, PASSWORD, "remove_replaced", feed+" "+url).Status, 200)
	}
	eq(t, link()["properties"], before["properties"])
}

// backup: no app can move the profile
func TestBackupNoApp(t *testing.T) {
	a := newApp(t)
	tok := a.Token(a.RegisterClient("mover.example"), "write:/appdata/mover.example/ write:/.well-known/about.md")
	for _, rel := range []string{BACKUP_REL, FORMER_PROFILE_REL} {
		eq(t, a.HostMeta(tok, obj{"action": "add", "rel": rel, "href": ORIGIN + "/appdata/mover.example/b.json"}).Obj()["error"], "rel_not_allowed")
	}
	r := a.HostMeta(tok, obj{"action": "set-property", "property": REDIRECT_PROFILE_PROP, "value": "https://evil.example/"})
	eq(t, []any{r.Status, r.Obj()["error"]}, []any{403, "property_not_allowed"})
}
