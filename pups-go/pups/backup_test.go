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
