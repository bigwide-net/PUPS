package pups

// /pups/backup-settings: the backup files of the domain (Site Profiles "Moving to another domain"). A backup file is on
// another host and says where the profile is; readers remember its address, and find the owner's new domain through it
// if this one is ever lost. The page keeps the links to the files in host-meta.json, and makes their content. The same
// as pups-ui's backup.ts and pups-php's backup.php.

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

const BACKUP_REL = "https://bigwide.net/ns/backup"
const PRIMARY_REL = "https://bigwide.net/ns/primary"
const FORMER_PROFILE_REL = "https://bigwide.net/ns/former-profile"
const REDIRECT_PROFILE_PROP = "https://bigwide.net/ns/redirect-profile"
const REPLACES_PROP = "https://bigwide.net/ns/replaces"
const MAX_BACKUPS = 10

var portRe = regexp.MustCompile(`:\d+$`)

// backupUrls are the addresses of the backup files in host-meta.json.
func backupUrls(doc obj) []string {
	var urls []string
	for _, l := range asList(doc["links"]) {
		if href := str(asObj(l)["href"]); str(asObj(l)["rel"]) == BACKUP_REL && href != "" {
			urls = append(urls, href)
		}
	}
	return urls
}

// backupUrl is the address of a backup file as the owner entered it, in canonical form, or why it can't be one.
func backupUrl(input, ownerHost string) (href, errMsg string) {
	if e := try[*HttpError](func() { href = canonicalHref(strings.TrimSpace(input)) }); e != nil {
		return "", "Enter the full address of the backup file, such as https://example.github.io/backup.json."
	}
	u, err := url.Parse(href)
	if err != nil || u.Scheme != "https" || strings.Contains(href, "#") {
		return "", "The address must start with https:// and have no user name, password or #."
	}
	own := portRe.ReplaceAllString(ownerHost, "")
	host := strings.TrimRight(u.Hostname(), ".")
	if host == own || strings.HasSuffix(host, "."+own) {
		return "", "The backup file must be on another domain: on " + own + ", it would be lost together with your domain."
	}
	return href, ""
}

// backupFile is a backup file that says that nothing has happened; owner.js makes the other ones.
func backupFile(host string) string {
	return fmt.Sprintf(`{
  "subject": "https://%[1]s/",
  "links": [
    {
      "rel": "%[2]s",
      "href": "https://%[1]s/"
    }
  ]
}`, host, PRIMARY_REL)
}

func backupEndpoint(req *Request, ctx *Ctx) *Response {
	c := ctx.Config
	return htmlErrors(c, func() *Response {
		form := requestForm(req)
		change := has(form, "add_backup") || has(form, "remove_backup")
		input := fieldValue(form, "backup_url", 4096)
		action := "view backup page"
		if change {
			action = "change backup"
		}
		_, res := guardOwner(req, ctx, "Backup", "Confirm that you are the owner of <strong>"+h(c.Host)+"</strong> to change the backup of your domain.",
			"/pups/backup-settings", action, func(err string) *Response { return backupPage(ctx, "", err, input) })
		if res != nil {
			return res
		}
		if !change {
			return backupPage(ctx, "", "", "")
		}
		if remove := field(form, "remove_backup", 4096); remove != nil {
			modifyHostMeta(ctx, func(doc obj) bool {
				links := asList(doc["links"])
				kept := []any{}
				for _, l := range links {
					if str(asObj(l)["rel"]) != BACKUP_REL || str(asObj(l)["href"]) != *remove {
						kept = append(kept, l)
					}
				}
				doc["links"] = kept
				return len(kept) != len(links)
			}, false)
			return backupPage(ctx, *remove+" is no longer a backup of your domain.", "", "")
		}
		href, errMsg := backupUrl(input, c.Host)
		if errMsg != "" {
			return backupPage(ctx, "", errMsg, input)
		}
		full := false
		modifyHostMeta(ctx, func(doc obj) bool {
			urls := backupUrls(doc)
			full = len(urls) >= MAX_BACKUPS
			if full || contains(urls, href) {
				return false
			}
			doc["links"] = append(asList(doc["links"]), obj{"rel": BACKUP_REL, "type": "application/json", "href": href})
			return true
		}, true)
		if full {
			return backupPage(ctx, "", fmt.Sprintf("At most %d backup files. Remove one first.", MAX_BACKUPS), input)
		}
		return backupPage(ctx, "Added. Apps that follow you remember this address from now on.", "", "")
	})
}

// backupPage is the backup page. refused is an address that was refused, shown again.
func backupPage(ctx *Ctx, message, errMsg, refused string) *Response {
	c := ctx.Config
	meta := currentHostMeta(ctx)
	if errMsg == "" {
		errMsg = meta.Error
	}
	st := 200
	if errMsg != "" {
		st = 400
	}
	return page(c, "Backup", `<h1>Backup</h1>
`+status(message)+`
`+alert(errMsg)+`
<p>If you ever lose <strong>`+h(c.Host)+`</strong>, a backup file tells the people who follow you where to find you. It is a small file
on another website. Their apps remember its address, so set it up while your domain works: it can’t help anyone who hasn’t seen it before.</p>
<form method="post" data-session>
`+backupSection(backupUrls(meta.Doc), refused)+`
`+ownerConfirm(ctx, "Confirm changes", "", true)+`
<p><button type="submit" name="show" value="1" data-view>Reload</button></p>
</form>
`+backupGenerator(c.Host), PageOpts{Nav: nav(c, "/pups/backup-settings"), Status: st})
}

// backupSection are the files that host-meta.json links, inside the form of the page.
func backupSection(urls []string, refused string) string {
	list := `<p>You have no backup file yet.</p>`
	if len(urls) > 0 {
		list = `<table>
<thead><tr><th scope="col">Address</th><th scope="col">Actions</th></tr></thead>
<tbody>
`
		for _, u := range urls {
			list += `<tr>
<td><code>` + h(visible(u)) + `</code></td>
<td><button type="submit" name="remove_backup" value="` + h(u) + `">Remove</button></td>
</tr>
`
		}
		list += `</tbody>
</table>
<p>To change a backup file’s address, add the new one first, and keep the old file and its entry here for a few months.</p>`
	}
	return `<section aria-labelledby="backup-heading">
<h2 id="backup-heading">Your backup files</h2>
` + list + `
<label>Address of the file
<input type="url" name="backup_url" value="` + h(refused) + `" placeholder="https://example.github.io/backup.json" spellcheck="false">
<small>Put the file online first, on a service that doesn’t depend on your domain, such as GitHub Pages.</small></label>
<p><button type="submit" name="add_backup" value="1">Add</button></p>
</section>`
}

// backupGenerator makes the content of a backup file in the browser (owner.js, `[data-backup-generator]`); without
// script, the one for now.
func backupGenerator(host string) string {
	return `<section aria-labelledby="generator-heading" data-backup-generator>
<h2 id="generator-heading">Make a backup file</h2>
<p>Save this as a file, for example <code>backup.json</code>, and upload it to the other service.</p>
<label>The domain the file is about
<input type="text" name="subject" value="` + h(host) + `" spellcheck="false" autocapitalize="off"></label>
<label>Where the profile is now
<input type="text" name="primary" value="` + h(host) + `" spellcheck="false" autocapitalize="off">
<small>The same domain, as long as you have it. If you lose it, enter your new domain here, and replace the file.</small></label>
<pre data-backup-file>` + h(backupFile(host)) + `</pre>
<p><button type="button" data-backup-copy>Copy</button> <button type="button" data-backup-download>Download</button></p>
<div data-backup-moved hidden>
<p>The new domain must confirm the move. Its <code>host-meta.json</code> needs this link:</p>
<pre></pre>
</div>
</section>`
}
