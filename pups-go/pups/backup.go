package pups

// /pups/backup-settings: the backup files of the domain (Site Profiles "Moving to another domain"). A backup file is on
// another host and says where the profile is; readers remember its address, and find the owner's new domain through it
// if this one is ever lost. The page keeps the links to the files in host-meta.json, and makes their content. The same
// as pups-ui's backup.ts and pups-php's backup.php. It also has the entries of a move: the redirect of the old
// domain, and the former domains of the new one, with the former addresses of its feeds.

import (
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

const BACKUP_REL = "https://bigwide.net/ns/backup"
const PRIMARY_REL = "https://bigwide.net/ns/primary"
const FORMER_PROFILE_REL = "https://bigwide.net/ns/former-profile"
const REDIRECT_PROFILE_PROP = "https://bigwide.net/ns/redirect-profile"
const REPLACES_PROP = "https://bigwide.net/ns/replaces"
const MAX_BACKUPS = 10
const MAX_FORMER_PROFILES = 20

// MAX_REPLACED is the number of former addresses per feed.
const MAX_REPLACED = 10

var MOVE_ACTIONS = []string{"add_former", "remove_former", "set_redirect", "remove_redirect", "add_replaced", "remove_replaced"}

var portRe = regexp.MustCompile(`:\d+$`)
var moveDomainRe = regexp.MustCompile(`(?i)^(?:https?://)?([^/?#@:\s]+)/?$`)

// linkedUrls are the addresses of the links with a relation in host-meta.json.
func linkedUrls(doc obj, rel string) []string {
	var urls []string
	for _, l := range asList(doc["links"]) {
		if href := str(asObj(l)["href"]); str(asObj(l)["rel"]) == rel && href != "" {
			urls = append(urls, href)
		}
	}
	return urls
}

// backupUrls are the addresses of the backup files in host-meta.json.
func backupUrls(doc obj) []string { return linkedUrls(doc, BACKUP_REL) }

// removeLinked removes a link, and returns whether there was one.
func removeLinked(doc obj, rel, href string) bool {
	links := asList(doc["links"])
	kept := []any{}
	for _, l := range links {
		if str(asObj(l)["rel"]) != rel || str(asObj(l)["href"]) != href {
			kept = append(kept, l)
		}
	}
	doc["links"] = kept
	return len(kept) != len(links)
}

// redirectProfile is where the profile redirects to, as `https://<domain>/`, or "".
func redirectProfile(doc obj) string { return str(asObj(doc["properties"])[REDIRECT_PROFILE_PROP]) }

// feedLinks are the links to feeds in host-meta.json.
func feedLinks(doc obj) []obj {
	var links []obj
	for _, x := range asList(doc["links"]) {
		if l := asObj(x); str(l["rel"]) == FEED_REL && str(l["href"]) != "" {
			links = append(links, l)
		}
	}
	return links
}

// replacesOf are the former addresses of a feed (`replaces`).
func replacesOf(link obj) []string {
	return strings.Fields(str(asObj(link["properties"])[REPLACES_PROP]))
}

func setReplaces(link obj, urls []string) {
	props := asObj(link["properties"])
	if props == nil {
		props = obj{}
	}
	delete(props, REPLACES_PROP)
	if len(urls) > 0 {
		props[REPLACES_PROP] = strings.Join(urls, " ")
	}
	if link["properties"] = props; len(props) == 0 {
		delete(link, "properties")
	}
}

// feedTitle is the title of a feed in host-meta.json, or "".
func feedTitle(link obj) string {
	titles := asObj(link["titles"])
	if t := str(titles["default"]); t != "" {
		return t
	}
	for _, k := range slices.Sorted(maps.Keys(titles)) {
		if t := str(titles[k]); t != "" {
			return t
		}
	}
	return ""
}

// domainOf is an origin as people write it: the domain.
func domainOf(origin string) string {
	return strings.TrimSuffix(strings.TrimPrefix(origin, "https://"), "/")
}

func bareHost(host string) string {
	return strings.TrimPrefix(portRe.ReplaceAllString(host, ""), "www.")
}

// replacedUrl is the former address of a feed as the owner entered it, in canonical form, or why it can't be one.
func replacedUrl(input, ownerHost string) (href, errMsg string) {
	e := try[*HttpError](func() { href = canonicalHref(strings.TrimSpace(input)) })
	u, err := url.Parse(href)
	if e != nil || err != nil || strings.Contains(href, "#") {
		return "", "Enter the full address that the feed had, such as https://old.example.com/feed.json."
	}
	if bareHost(u.Host) == bareHost(ownerHost) {
		return "", "Enter an address on your former domain, not on " + ownerHost + "."
	}
	return href, ""
}

// moveOrigin is the other domain of a move as the owner entered it (a domain, a handle or a URL of it), as
// `https://<domain>/`, or why it can't be one.
func moveOrigin(input, ownerHost string) (origin, errMsg string) {
	host := ""
	if m := moveDomainRe.FindStringSubmatch(strings.TrimLeft(strings.TrimSpace(input), "@")); m != nil {
		host = asciiHost(m[1])
	}
	if !isDomain(host) {
		return "", "Enter only the domain, such as example.com."
	}
	if bareHost(host) == bareHost(ownerHost) {
		return "", "Enter another domain than " + ownerHost + "."
	}
	return "https://" + host + "/", ""
}

// changeReplaced adds or removes a former address of a feed.
func changeReplaced(ctx *Ctx, add bool, feed, old string) (message, errMsg string) {
	find := func(doc obj) obj {
		for _, l := range feedLinks(doc) {
			if str(l["href"]) == feed {
				return l
			}
		}
		return nil
	}
	if !add {
		modifyHostMeta(ctx, func(doc obj) bool {
			link := find(doc)
			urls := replacesOf(link)
			if !contains(urls, old) {
				return false
			}
			setReplaces(link, slices.DeleteFunc(urls, func(u string) bool { return u == old }))
			return true
		}, false)
		return old + " is no longer a former address of " + feed + ".", ""
	}
	href, errMsg := replacedUrl(old, ctx.Config.Host)
	if errMsg != "" {
		return "", errMsg
	}
	modifyHostMeta(ctx, func(doc obj) bool {
		errMsg = ""
		link := find(doc)
		if link == nil {
			errMsg = "Choose one of your feeds."
			return false
		}
		urls := replacesOf(link)
		if contains(urls, href) {
			return false
		}
		for _, l := range feedLinks(doc) {
			if contains(replacesOf(l), href) {
				errMsg = href + " is a former address of " + str(l["href"]) + " already. Remove it there first."
				return false
			}
		}
		if len(urls) >= MAX_REPLACED {
			errMsg = fmt.Sprintf("At most %d former addresses for each feed. Remove one first.", MAX_REPLACED)
			return false
		}
		setReplaces(link, append(urls, href))
		return true
	}, true)
	if errMsg != "" {
		return "", errMsg
	}
	return "Added. Apps that move people here replace " + href + " with " + feed + ".", ""
}

// changeMove changes the former domains or the redirect. value is what the owner entered, or for a removal the stored
// value.
func changeMove(ctx *Ctx, action, value string) (message, errMsg string) {
	host := ctx.Config.Host
	switch action {
	case "remove_former":
		modifyHostMeta(ctx, func(doc obj) bool { return removeLinked(doc, FORMER_PROFILE_REL, value) }, false)
		return domainOf(value) + " is no longer a former domain of this profile.", ""
	case "remove_redirect":
		modifyHostMeta(ctx, func(doc obj) bool {
			if redirectProfile(doc) == "" {
				return false
			}
			delete(asObj(doc["properties"]), REDIRECT_PROFILE_PROP)
			return true
		}, false)
		return "This profile no longer redirects. Apps that have already followed it stay at the new domain.", ""
	}
	origin, errMsg := moveOrigin(value, host)
	if errMsg != "" {
		return "", errMsg
	}
	domain := domainOf(origin)
	if action == "set_redirect" {
		modifyHostMeta(ctx, func(doc obj) bool {
			if redirectProfile(doc) == origin {
				return false
			}
			props := asObj(doc["properties"])
			if props == nil {
				props = obj{}
				doc["properties"] = props
			}
			props[REDIRECT_PROFILE_PROP] = origin
			return true
		}, true)
		return "This profile redirects to " + domain + " now. Apps follow once " + domain + " names " + host + " as a former domain.", ""
	}
	modifyHostMeta(ctx, func(doc obj) bool {
		formers := linkedUrls(doc, FORMER_PROFILE_REL)
		known := contains(formers, origin)
		errMsg = ""
		if redirectProfile(doc) == origin {
			errMsg = "This profile redirects to " + domain + ". Stop the redirect first, or apps would go in a circle."
		} else if !known && len(formers) >= MAX_FORMER_PROFILES {
			errMsg = fmt.Sprintf("At most %d former domains. Remove one first.", MAX_FORMER_PROFILES)
		}
		if errMsg != "" || known {
			return false
		}
		doc["links"] = append(asList(doc["links"]), obj{"rel": FORMER_PROFILE_REL, "href": origin})
		return true
	}, true)
	if errMsg != "" {
		return "", errMsg
	}
	return "Added. Apps that follow " + domain + " can move here now.", ""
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

// backupFields is what the fields of the page held, shown again if it was refused.
type backupFields struct{ url, former, newDomain, feed, oldFeed string }

func backupEndpoint(req *Request, ctx *Ctx) *Response {
	c := ctx.Config
	return htmlErrors(c, func() *Response {
		form := requestForm(req)
		move := ""
		for _, a := range MOVE_ACTIONS {
			if has(form, a) {
				move = a
				break
			}
		}
		change := has(form, "add_backup") || has(form, "remove_backup") || move != ""
		entered := backupFields{fieldValue(form, "backup_url", 4096), fieldValue(form, "former_domain", 512), fieldValue(form, "redirect_domain", 512),
			fieldValue(form, "replacing_feed", 4096), fieldValue(form, "replaced_url", 4096)}
		action := "view backup page"
		if change {
			action = "change backup"
		}
		_, res := guardOwner(req, ctx, "Backup", "Confirm that you are the owner of <strong>"+h(c.Host)+"</strong> to change the backup of your domain.",
			"/pups/backup-settings", action, func(err string) *Response { return backupPage(ctx, "", err, entered) })
		if res != nil {
			return res
		}
		if !change {
			return backupPage(ctx, "", "", backupFields{})
		}
		if remove := field(form, "remove_backup", 4096); remove != nil {
			modifyHostMeta(ctx, func(doc obj) bool { return removeLinked(doc, BACKUP_REL, *remove) }, false)
			return backupPage(ctx, *remove+" is no longer a backup of your domain.", "", backupFields{})
		}
		if move != "" {
			var message, errMsg string
			value := fieldValue(form, move, 8193)
			switch move {
			case "add_former":
				value = entered.former
			case "set_redirect":
				value = entered.newDomain
			}
			switch move {
			case "add_replaced":
				message, errMsg = changeReplaced(ctx, true, entered.feed, entered.oldFeed)
			case "remove_replaced":
				// The feed's address, a space, and the former one.
				feed, old, _ := strings.Cut(value, " ")
				message, errMsg = changeReplaced(ctx, false, feed, old)
			default:
				message, errMsg = changeMove(ctx, move, value)
			}
			if errMsg != "" {
				return backupPage(ctx, "", errMsg, entered)
			}
			return backupPage(ctx, message, "", backupFields{})
		}
		href, errMsg := backupUrl(entered.url, c.Host)
		if errMsg != "" {
			return backupPage(ctx, "", errMsg, entered)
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
			return backupPage(ctx, "", fmt.Sprintf("At most %d backup files. Remove one first.", MAX_BACKUPS), entered)
		}
		return backupPage(ctx, "Added. Apps that follow you remember this address from now on.", "", backupFields{})
	})
}

// backupPage is the backup page.
func backupPage(ctx *Ctx, message, errMsg string, entered backupFields) *Response {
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
`+ // The first button of a form is the one that Enter presses: not one that removes something.
		`<button type="submit" name="show" value="1" data-view hidden>Reload</button>
`+backupSection(backupUrls(meta.Doc), entered.url)+`
`+moveSections(c.Host, meta.Doc, entered)+`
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

// moveSections are the entries of a move to or from another domain, inside the form of the page.
func moveSections(host string, doc obj, entered backupFields) string {
	host = h(host)
	move := `<p>If you leave ` + host + ` for another domain, the people who follow you can come along. Set up the new domain first, and add
` + host + ` to its former domains: without that, nobody is moved.</p>`
	if redirect := redirectProfile(doc); redirect != "" {
		move = `<p>This profile redirects to <strong>` + h(visible(domainOf(redirect))) + `</strong>. Keep ` + host + ` for at least a year, so that everybody’s apps notice.</p>
<p><button type="submit" name="remove_redirect" value="1">Stop the redirect</button></p>`
	}
	formers := `<p>Was this profile at another domain before? Add it here to confirm that you moved to ` + host + `.</p>`
	if urls := linkedUrls(doc, FORMER_PROFILE_REL); len(urls) > 0 {
		formers = `<table>
<thead><tr><th scope="col">Domain</th><th scope="col">Actions</th></tr></thead>
<tbody>
`
		for _, u := range urls {
			formers += `<tr>
<td><code>` + h(visible(domainOf(u))) + `</code></td>
<td><button type="submit" name="remove_former" value="` + h(u) + `">Remove</button></td>
</tr>
`
		}
		formers += `</tbody>
</table>`
	}
	return `<section aria-labelledby="move-heading">
<h2 id="move-heading">Move to another domain</h2>
` + move + `
<label>New domain
<input type="text" name="redirect_domain" value="` + h(entered.newDomain) + `" placeholder="new.example.com" spellcheck="false" autocapitalize="off">
<small>If you have backup files, change them to the new domain, too. Apps warn your followers if the files and the redirect disagree.</small></label>
<p><button type="submit" name="set_redirect" value="1">Redirect to this domain</button></p>
</section>
<section aria-labelledby="former-heading">
<h2 id="former-heading">Former domains</h2>
` + formers + `
<label>Former domain
<input type="text" name="former_domain" value="` + h(entered.former) + `" placeholder="old.example.com" spellcheck="false" autocapitalize="off">
<small>The old domain must redirect here, or its backup file must name ` + host + `.</small></label>
<p><button type="submit" name="add_former" value="1">Add</button></p>
</section>
` + replacesSection(host, doc, entered)
}

// replacesSection are the feeds that replace those of a former domain, inside the form of the page. host is HTML.
func replacesSection(host string, doc obj, entered backupFields) string {
	rows, options := "", ""
	for _, l := range feedLinks(doc) {
		href, title := str(l["href"]), feedTitle(l)
		name, label, selected := href, href, ""
		if title != "" {
			name, label = title, title+" ("+href+")"
		}
		if href == entered.feed {
			selected = " selected"
		}
		options += `<option value="` + h(href) + `"` + selected + `>` + h(visible(label)) + "</option>\n"
		for _, old := range replacesOf(l) {
			rows += `<tr>
<td>` + h(visible(name)) + `</td>
<td><code>` + h(visible(old)) + `</code></td>
<td><button type="submit" name="remove_replaced" value="` + h(href+" "+old) + `">Remove</button></td>
</tr>
`
		}
	}
	if rows != "" {
		rows = `<table>
<thead><tr><th scope="col">Feed</th><th scope="col">Former address</th><th scope="col">Actions</th></tr></thead>
<tbody>
` + rows + `</tbody>
</table>
`
	}
	fields := `<p>Your <code>host-meta.json</code> lists no feeds yet. The apps that write your feeds add them.</p>`
	if options != "" {
		fields = `<label>Feed
<select name="replacing_feed">
` + options + `</select></label>
<label>Its former address
<input type="url" name="replaced_url" value="` + h(entered.oldFeed) + `" placeholder="https://old.example.com/feed.json" spellcheck="false">
<small>Add its domain to the former domains, too: apps ignore the address otherwise.</small></label>
<p><button type="submit" name="add_replaced" value="1">Add</button></p>`
	}
	return `<section aria-labelledby="replaces-heading">
<h2 id="replaces-heading">Former addresses of your feeds</h2>
<p>If your feeds were on a former domain, add their old addresses. When people’s apps move to ` + host + `, they replace the old feeds with the new ones.</p>
` + rows + fields + `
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
<p>The new domain must confirm the move, for example under “Former domains” on its Backup page. Its <code>host-meta.json</code> needs this link:</p>
<pre></pre>
</div>
</section>`
}
