package pups

// Restricted feeds (RFC-18): who reads the feed file, its archives and its comment feeds, and what host-meta.json
// says. A port of pups-php's tests/restricted_test.php.

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"fmt"
	"strings"
	"sync"
	"testing"
)

const familyURL = ORIGIN + "/feed/family.json"

var familyMembers = []any{"bob.example.net", "carol.example.org"}

var (
	domainKeysMu sync.Mutex
	domainKeys   = map[string]SigningKey{}
)

// domainKey is the signing key of another domain. One per host for all tests: making keys is slow.
func domainKey(t *testing.T, host string) SigningKey {
	domainKeysMu.Lock()
	defer domainKeysMu.Unlock()
	k, found := domainKeys[host]
	if !found {
		k = signingKey(newApp(t).Ctx, false)
		domainKeys[host] = k
	}
	return k
}

// announceKeys puts the identity keys of a domain on the fake network.
func announceKeys(t *testing.T, a *TestApp, host string) {
	origin := "https://" + host
	a.Web[origin+"/.well-known/host-meta.json"] = HTTPResult{Status: 200, Body: jsonEncode(obj{"links": []any{identityLink(&Config{Base: origin, Issuer: origin})}})}
	a.Web[origin+JWKS_PATH] = HTTPResult{Status: 200, Body: jsonEncode(jwkSet(domainKey(t, host)))}
}

// tokenOf is an identity token of host for the server.
func tokenOf(t *testing.T, a *TestApp, host string, read bool) string {
	key := SigningKey{}
	if "https://"+host == ORIGIN {
		key = signingKey(a.Ctx, false)
	} else {
		key = domainKey(t, host)
	}
	return signIdentityToken(key, IdentityClaims{Iss: "https://" + host, Sub: "https://" + host + "/", Aud: ORIGIN, ClientID: "https://reader.example/client.json"}, a.Ctx.Now(), read)
}

// forgedToken is a read token of host with changed claims (nil removes one), signed with the key of signer.
func forgedToken(t *testing.T, a *TestApp, host, signer string, read bool, change obj) string {
	parts := strings.Split(tokenOf(t, a, host, read), ".")
	claims := jwtPart(strings.Join(parts, "."), 1)
	for k, v := range change {
		if v == nil {
			delete(claims, k)
		} else {
			claims[k] = v
		}
	}
	return signTestJwt(t, domainKey(t, signer), claims)
}

// signTestJwt signs claims as signIdentityToken() does.
func signTestJwt(t *testing.T, key SigningKey, claims obj) string {
	t.Helper()
	input := b64url([]byte(jsonEncode(obj{"typ": "at+jwt", "alg": "RS256", "kid": key.Kid}))) + "." + b64url([]byte(jsonEncode(claims)))
	digest := sha256.Sum256([]byte(input))
	signature, err := rsa.SignPKCS1v15(nil, privateKey(key.Pem), crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + b64url(signature)
}

func restrictTo(domains ...any) obj {
	return obj{"level": "restricted", "domains": append([]any{}, domains...)}
}

// familySetup is a server with a restricted feed of one post, which takes comments, and the token of its app.
func familySetup(t *testing.T) (*TestApp, string) {
	t.Helper()
	a := newApp(t, TestOpts{Config: map[string]any{"mentions": true, "comments": true, "writes_per_minute": 10000}})
	tok := a.Token(a.RegisterClient("app.example"), "write:/feed.json write:/feed/")
	for _, host := range []string{"bob.example.net", "carol.example.org", "mallory.example.com"} {
		announceKeys(t, a, host)
	}
	r := feedCreate(a, tok, "/feed/family.json", obj{"title": "Family", "_access": restrictTo(familyMembers...), "_submissions": cfSubmissions(obj{}, "full")})
	eq(t, r.Status, 201, r.Text)
	eq(t, feedPost(a, tok, obj{"id": "first", "content_text": "Hello family"}, "/feed/family.json").Status, 201)
	return a, tok
}

func getAs(a *TestApp, method, path, token string) *Res {
	h := H{}
	if token != "" {
		h["authorization"] = "Bearer " + token
	}
	return a.Req(method, path, h, "")
}

func statusAs(a *TestApp, path, token string) int {
	return getAs(a, "GET", path, token).Status
}

// changeFamily PUTs the stored feed again with another `_access`.
func changeFamily(a *TestApp, tok string, access obj) *Res {
	doc := feedStored(a, "/feed/family.json")
	doc["_access"] = access
	return a.Put("/feed/family.json", tok, jsonEncode(doc))
}

// restricted feeds: domains, and every doubt counts as restricted
func TestRestrictedDoubts(t *testing.T) {
	for _, d := range []any{"bob.example.net", "xn--bcher-kva.example"} {
		ok(t, isMemberDomain(d), fmt.Sprint(d, " is a domain"))
	}
	for _, d := range []any{"Bob.example.net", "localhost", "127.0.0.1", "bob.example.net.", "https://bob.example.net", "bob.example.net:8443", "@bob.example.net", "-a.example", "bob.example.net\n", "", 5, nil} {
		ok(t, !isMemberDomain(d), fmt.Sprint(d, " is no domain"))
	}
	for text, want := range map[string]bool{
		`{}`: false, `no JSON`: false, `{"_access":{"level":"public"}}`: false, `{"_access":{"level":"public"},`: true, `{"_access":null}`: true, `{"_access":"public"}`: true,
		`{"_access":[]}`: true, `{"_access":{}}`: true, `{"_access":{"level":"Public"}}`: true, `{"_access":{"level":"restricted","domains":"bob.example.net"}}`: true,
	} {
		domains, restricted := readersOfText(&text)
		eq(t, []any{restricted, len(domains)}, []any{want, 0}, text)
	}
	text := `{"_access":{"level":"restricted","domains":["bob.example.net","X"]}}`
	domains, _ := readersOfText(&text)
	eq(t, domains, []any{"bob.example.net"})
	c := newApp(t).Config
	for _, p := range []string{"/feed/family.json", "/feed/family/feed.000001.json", "/feed/family/comments/0.json", "/feed/FAMILY.json", "/Feed/family/Feed.000001.json"} {
		eq(t, accessOwner(p, c), "/feed/family.json", p)
	}
	eq(t, []any{accessOwner("/feed/family/a.jpg", c), accessOwner("/feed/feed.000001.json", c)}, []any{"", "/feed.json"})
}

// restricted feeds: are read by the owner, the members and the apps that write them
func TestRestrictedReaders(t *testing.T) {
	a, tok := familySetup(t)
	eq(t, a.Get("/personal-storage.json").Obj()["restricted_feeds"], true)
	identify := a.Token(a.RegisterClient("login.example"), "identify")
	bob, stranger := tokenOf(t, a, "bob.example.net", true), tokenOf(t, a, "mallory.example.com", true)
	good := []string{bob, tokenOf(t, a, "bob.example.net", false), tokenOf(t, a, "alice.pups.test", true), tok}
	bad := []string{"nonsense", "a.b.c", forgedToken(t, a, "bob.example.net", "bob.example.net", true, obj{"aud": "https://bob.example.net"}),
		forgedToken(t, a, "bob.example.net", "mallory.example.com", true, nil)}
	for _, path := range []string{"/feed/family.json", "/feed/%66amily.json", "/feed/family/feed.000000.json"} {
		for _, method := range []string{"GET", "HEAD"} {
			what := method + " " + path
			r := getAs(a, method, path, "")
			eq(t, []any{r.Status, r.Header("www-authenticate"), r.Header("cache-control"), r.Header("vary"), r.Header("access-control-allow-origin")},
				[]any{401, `Bearer identity="required"`, "no-store", "Authorization", "*"}, what)
			for _, x := range good {
				r := getAs(a, method, path, x)
				eq(t, []any{r.Status, r.Header("cache-control"), r.Header("vary")}, []any{200, "private, no-store", "Authorization"}, what)
			}
			r = getAs(a, method, path, stranger)
			eq(t, []any{r.Status, r.HasHeader("www-authenticate"), r.Header("cache-control")}, []any{403, false, "no-store"}, what)
			includes(t, getAs(a, method, path, identify).Header("www-authenticate"), `error="insufficient_scope"`)
			for _, x := range bad {
				r := getAs(a, method, path, x)
				eq(t, r.Status, 401, what)
				includes(t, r.Header("www-authenticate"), `error="invalid_token"`)
			}
		}
	}
	eq(t, asObj(getAs(a, "GET", "/feed/family.json", bob).Obj()["_access"])["domains"], familyMembers, "members see each other")
	eq(t, getAs(a, "GET", "/feed/family/feed.000000.json", bob).Obj()["_access"], obj{"level": "restricted"}, "archives have no list")
	// The answer never tells whether a file exists; media aren't protected.
	for _, path := range []string{"/feed/family/feed.000009.json", "/feed/family/comments/9.json"} {
		eq(t, []any{statusAs(a, path, ""), statusAs(a, path, stranger), statusAs(a, path, bob)}, []any{401, 403, 404}, path)
	}
	eq(t, []any{a.Put("/feed/family/media/x9.json", tok, "{}").Status, statusAs(a, "/feed/family/media/x9.json", "")}, []any{201, 200})
}

// restricted feeds: identity tokens are checked as RFC-10 says, with the keys kept
func TestRestrictedTokenChecks(t *testing.T) {
	a, _ := familySetup(t)
	const bob = "bob.example.net"
	s := a.Ctx.Now() / 1000
	check := func(change obj) string { return checkIdentityToken(a.Ctx, forgedToken(t, a, bob, bob, true, change)) }
	a.Fetched = nil
	for _, change := range []obj{{"exp": s - 61}, {"iat": s + 61}, {"nbf": s + 61}, {"iat": s, "exp": s + 86_401}, {"scope": "write"}, {"jti": ""}, {"client_id": nil},
		{"sub": "https://" + bob}, {"sub": "https://" + bob + "/x/"}, {"sub": "https://127.0.0.1/"}, {"aud": []any{ORIGIN}}, {"iat": "now"}, {"scope": nil}} {
		eq(t, check(change), "", jsonEncode(change))
	}
	eq(t, len(a.Fetched), 0, "bad tokens fetch nothing")
	eq(t, []any{check(nil), check(nil), len(a.Fetched)}, []any{bob, bob, 2}, "the keys are kept")
	eq(t, check(obj{"iss": "https://evil.example"}), "", "another issuer")
	// Keys are fetched again after five minutes at the earliest.
	jwks := "https://" + bob + JWKS_PATH
	keys := a.Web[jwks]
	a.Web[jwks] = HTTPResult{Status: 200, Body: `{"keys":[]}`}
	eq(t, check(nil), bob)
	a.Offset += 300_001
	eq(t, check(nil), "", "the key was withdrawn")
	// Redirects only to https.
	a.Offset += 300_001
	a.Web["https://"+bob+"/pups/keys2"] = keys
	a.Web[jwks] = HTTPResult{Status: 302, Headers: map[string]string{"location": "/pups/keys2"}}
	eq(t, check(nil), bob)
	a.Offset += 300_001
	a.Web[jwks] = HTTPResult{Status: 302, Headers: map[string]string{"location": "http://" + bob + "/pups/keys2"}}
	eq(t, check(nil), "")
}

// restricted feeds: at most 60 domains are looked up per minute; known ones and the owner go on
func TestRestrictedDiscoveryLimit(t *testing.T) {
	a, _ := familySetup(t)
	// The clock starts at the beginning of a minute, so that the test can't run into the next one.
	a.Offset = 60_000 - a.Ctx.Now()%60_000
	get := func(host string) *Res { return getAs(a, "GET", "/feed/family.json", tokenOf(t, a, host, true)) }
	unknown := func(i int) *Res {
		host := fmt.Sprintf("d%d.example.com", i)
		return getAs(a, "GET", "/feed/family.json", forgedToken(t, a, "mallory.example.com", "mallory.example.com", true, obj{"iss": "https://" + host, "sub": "https://" + host + "/"}))
	}
	eq(t, get("bob.example.net").Status, 200)
	for i := 1; i < 60; i++ {
		eq(t, unknown(i).Status, 401)
	}
	r := unknown(60)
	eq(t, []any{r.Status, r.Header("retry-after"), r.Header("cache-control")}, []any{429, "60", "no-store"})
	eq(t, []any{get("bob.example.net").Status, get("alice.pups.test").Status}, []any{200, 200})
	a.Offset += 60_000
	eq(t, get("carol.example.org").Status, 200)
}

// restricted feeds: stay restricted unless an app says otherwise
func TestRestrictedStays(t *testing.T) {
	a, tok := familySetup(t)
	doc := feedStored(a, "/feed/family.json")
	put := func(doc obj, path string) []any {
		r := a.Put(path, tok, jsonEncode(doc))
		return []any{r.Status, r.Obj()["error"]}
	}
	const path = "/feed/family.json"
	eq(t, put(cfWithout(doc, "_access"), path), []any{409, "access_missing"})
	eq(t, put(cfWithout(doc, "_pups"), path), []any{409, "access_missing"})
	many := []any{}
	for i := 0; i <= MAX_DOMAINS; i++ {
		many = append(many, fmt.Sprintf("d%d.example.com", i))
	}
	for _, access := range []any{"restricted", obj{"level": "secret"}, obj{"level": "restricted"}, restrictTo("Not a domain"), restrictTo(many...)} {
		changed := copyObj(doc)
		changed["_access"] = access
		eq(t, put(changed, path), []any{400, "invalid_access"})
	}
	eq(t, put(cfWithout(doc, "_pups"), "/feed/plain.json"), []any{400, "invalid_access"})
	eq(t, feedStored(a, path), doc, "nothing was stored")
	// A removed member can't read any more, also with a token that is still valid.
	carol := tokenOf(t, a, "carol.example.org", true)
	eq(t, statusAs(a, path, carol), 200)
	eq(t, changeFamily(a, tok, restrictTo("bob.example.net")).Status, 200)
	eq(t, []any{statusAs(a, path, carol), statusAs(a, "/feed/family/feed.000000.json", carol)}, []any{403, 403})
}

// restricted feeds: can only be where the tokens are for
func TestRestrictedUnsupported(t *testing.T) {
	a, tok := feedApp(t, nil)
	a.Config.IdentityTokens = false
	eq(t, a.Get("/personal-storage.json").Obj()["restricted_feeds"], nil)
	r := feedCreate(a, tok, "/feed/family.json", obj{"_access": restrictTo(familyMembers...)})
	eq(t, []any{r.Status, r.Obj()["error"], a.Ctx.Files.Read("/feed/family.json") == nil}, []any{409, "access_unsupported", true})
}

// restricted feeds: are marked in host-meta.json by the server alone
func TestRestrictedHostMeta(t *testing.T) {
	a, tok := familySetup(t)
	access := func() any {
		for _, l := range asList(a.Get("/.well-known/host-meta.json").Obj()["links"]) {
			if asObj(l)["href"] == familyURL {
				return asObj(asObj(l)["properties"])[ACCESS_PROP]
			}
		}
		return "no link"
	}
	add := obj{"action": "add", "rel": FEED_REL, "href": familyURL, "titles": obj{"default": "Family"}}
	eq(t, a.HostMeta(tok, cfMerge(obj{"properties": obj{ACCESS_PROP: "personal"}}, add)).Status, 403)
	eq(t, a.HostMeta(tok, add).Status, 201)
	eq(t, access(), "restricted")
	eq(t, changeFamily(a, tok, obj{"level": "public"}).Status, 200)
	eq(t, []any{statusAs(a, "/feed/family.json", ""), statusAs(a, "/feed/family/feed.000000.json", ""), access()}, []any{200, 200, nil})
	eq(t, changeFamily(a, tok, restrictTo(familyMembers...)).Status, 200)
	eq(t, []any{statusAs(a, "/feed/family/feed.000000.json", ""), access()}, []any{401, "restricted"})
}

// restricted feeds: are no topic of the WebSub hub
func TestRestrictedWebsub(t *testing.T) {
	a, tok := familySetup(t)
	eq(t, feedCreate(a, tok, "/feed/news.json", nil).Status, 201)
	eq(t, []any{feedStored(a, "/feed/family.json")["hubs"] != nil, feedStored(a, "/feed/news.json")["hubs"] != nil}, []any{false, true})
	eq(t, []any{getAs(a, "GET", "/feed/family.json", tok).HasHeader("link"), a.Get("/feed/news.json").HasHeader("link")}, []any{false, true})
	eq(t, hubReq(a, map[string]string{"hub.topic": familyURL, "hub.callback": "https://reader.example/cb"}).Status, 400)
}

// restricted feeds: are listed with their members on the feeds page
func TestRestrictedFeedsPage(t *testing.T) {
	a, tok := familySetup(t)
	feedCreate(a, tok, "/feed/diary.json", obj{"_access": restrictTo()})
	feedCreate(a, tok, "/feed/news.json", nil)
	page := a.Post("/pups/feed-settings", F{"password", PASSWORD, "show", "1"}).Text
	includes(t, page, "<code>"+familyURL+`</code></a></td><td>Only you and:<ul><li><a href="https://bob.example.net/">bob.example.net</a></li>`+
		`<li><a href="https://carol.example.org/">carol.example.org</a></li></ul></td>`)
	includes(t, page, "/feed/diary.json</code></a></td><td>Only you</td>")
	includes(t, page, "/feed/news.json</code></a></td><td>Everyone</td>")
}

// restricted feeds: take comments from members only, and go with everything that belongs to them
func TestRestrictedComments(t *testing.T) {
	a, tok := familySetup(t)
	comment := func(host string) []any {
		status := a.Get(cfReplyTo(t, a, host, familyURL+"#first"), H{"accept": "application/json"}).Obj()
		return []any{status["status"], status["code"]}
	}
	eq(t, comment("mallory.example.com"), []any{"failure", "restricted"})
	eq(t, comment("bob.example.net"), []any{"success", nil})
	own := func(id, target string) {
		eq(t, feedPost(a, tok, obj{"id": id, "content_html": "<p>Thanks!</p>", "_source": obj{"accounts": obj{"socialspec": "@alice.pups.test"}, "inReplyTo": target}}, "/feed/family.json").Status, 201)
		cfWebmention(a, cfComments, familyURL+"#"+id, target)
		processQueue(a.Ctx)
	}
	// The owner's own comment is published at once.
	own("mine", familyURL+"#first")
	const path = "/feed/family/comments/0.json"
	eq(t, []any{statusAs(a, path, ""), statusAs(a, path, tokenOf(t, a, "mallory.example.com", true))}, []any{401, 403})
	doc := getAs(a, "GET", path, tokenOf(t, a, "bob.example.net", true)).Obj()
	eq(t, []any{len(asList(doc["items"])), doc["_access"]}, []any{2, obj{"level": "restricted"}})
	// It never gets into a public feed.
	feedCreate(a, tok, "/feed/news.json", obj{"_submissions": cfSubmissions(obj{}, "full")})
	feedPost(a, tok, obj{"id": "n1", "content_text": "News"}, "/feed/news.json")
	own("other", ORIGIN+"/feed/news.json#n1")
	ok(t, a.Ctx.Files.Read("/feed/news/comments/0.json") == nil, "no comment in the public feed")

	a.Put("/feed/family/media/x9.json", tok, "{}")
	eq(t, a.Req("DELETE", "/feed/family.json", H{"authorization": "Bearer " + tok}, "").Status, 204)
	for _, p := range []string{"/feed/family.json", "/feed/family/feed.000000.json", path} {
		eq(t, []any{a.Ctx.Files.Read(p) == nil, statusAs(a, p, "")}, []any{true, 404}, p)
	}
	eq(t, statusAs(a, "/feed/family/media/x9.json", ""), 200, "media stay")
}

// restricted feeds: publish the comments of members at once, unless the feed asks for approval
func TestRestrictedAutoApprove(t *testing.T) {
	a, tok := familySetup(t)
	calls := moderator(a, obj{"safe": 0.1}, 200, false)
	eq(t, saveModeration(a, F{"moderation_enabled", "1", "moderation_notify", "1", "moderation_key", "sk-1"}).Status, 200)
	reply := func(host string, id ...string) any {
		t.Helper()
		return a.Get(cfReplyTo(t, a, host, familyURL+"#first", id...), H{"accept": "application/json"}).Obj()["status"]
	}
	eq(t, []any{reply("bob.example.net"), len(*calls)}, []any{"success", 0}, "published, and never rated")
	item := asObj(cfInboxItems(a)[0])
	eq(t, []any{cfAt(item, "_inbox", "type"), cfColumn(cfAt(item, "_actions", "actions"), "template"), cfAt(item, "_pups", "moderation")}, []any{"reply", []any{"reject", "dismiss"}, nil})
	includes(t, str(item["content_html"]), "Published at once, as a comment by a member of the feed.")
	eq(t, cfInboxAction(a, str(item["id"]), "reject").Status, 200)
	ok(t, a.Ctx.Files.Read("/feed/family/comments/0.json") == nil, "no comments left")
	// Without the notifications, it doesn't get into the inbox.
	saveModeration(a, F{})
	eq(t, reply("carol.example.org"), "success")
	eq(t, cfInboxIds(a), []any{})

	access := func(autoApprove any) obj {
		return cfMerge(obj{"autoApprove": autoApprove}, restrictTo(familyMembers...))
	}
	for _, bad := range []any{"no", nil} {
		r := changeFamily(a, tok, access(bad))
		eq(t, []any{r.Status, r.Obj()["error"]}, []any{400, "invalid_access"})
	}
	eq(t, changeFamily(a, tok, access(false)).Status, 200)
	eq(t, reply("bob.example.net", "r-2"), "pending")
	// A public feed never does it, whatever _access says.
	eq(t, changeFamily(a, tok, obj{"level": "public", "autoApprove": true}).Status, 200)
	eq(t, reply("mallory.example.com", "r-3"), "pending")
}

var familyParts = []string{"/feed/family/feed.000000.json", "/feed/family/feed.000001.json", "/feed/family/comments/0.json", "/feed/family/comments/0/c1.json"}

// publicFamily is an existing public feed with two archives and comment feeds.
func publicFamily(t *testing.T) (*TestApp, string) {
	t.Helper()
	a, tok := familySetup(t)
	eq(t, changeFamily(a, tok, obj{"level": "public"}).Status, 200)
	for i := 0; i < 25; i++ {
		feedPost(a, tok, obj{"id": fmt.Sprint("p", i), "content_text": "Hi"}, "/feed/family.json")
	}
	for _, p := range familyParts[2:] {
		a.Ctx.Files.Write(p, `{"version":"https://jsonfeed.org/version/1.1","title":"Comments","items":[]}`)
	}
	return a, tok
}

// restricted feeds: the archives and comment feeds of an existing feed are marked, and opened again
func TestRestrictedMarks(t *testing.T) {
	a, tok := publicFamily(t)
	marks := func(want any) {
		t.Helper()
		for _, p := range familyParts {
			eq(t, feedStored(a, p)["_access"], want, p)
		}
	}
	marks(nil)
	eq(t, changeFamily(a, tok, restrictTo(familyMembers...)).Status, 200)
	marks(obj{"level": "restricted"})
	eq(t, changeFamily(a, tok, obj{"level": "public"}).Status, 200)
	marks(nil)
}

// restricted feeds: stay closed without their feed file
func TestRestrictedLostFeedFile(t *testing.T) {
	a, tok := publicFamily(t)
	changeFamily(a, tok, restrictTo(familyMembers...))
	const path = "/feed/family.json"
	doc := feedStored(a, path)
	bob, owner := tokenOf(t, a, "bob.example.net", true), tokenOf(t, a, "alice.pups.test", true)
	for _, broken := range []string{"", `{"items": [`, "[]"} {
		if broken == "" {
			a.Ctx.Files.Delete(path)
		} else {
			a.Ctx.Files.Write(path, broken)
		}
		for _, p := range familyParts {
			eq(t, []any{statusAs(a, p, ""), statusAs(a, p, bob), statusAs(a, p, owner), statusAs(a, p, tok)}, []any{401, 403, 200, 200}, p, broken)
		}
		for _, without := range []obj{cfWithout(doc, "_access"), cfWithout(cfWithout(doc, "_access"), "_pups")} {
			r := a.Put(path, tok, jsonEncode(without))
			eq(t, []any{r.Status, r.Obj()["error"]}, []any{409, "access_missing"})
		}
	}
	a.Ctx.Files.Delete(path)
	eq(t, a.Put(path, tok, jsonEncode(cfMerge(obj{"_access": obj{"level": "public"}, "items": []any{}}, doc))).Status, 201)
	eq(t, statusAs(a, familyParts[0], ""), 200)
}

// restricted feeds: are refused while they link to archives the server did not make
func TestRestrictedForeignArchives(t *testing.T) {
	a, tok := feedApp(t, nil)
	a.Put("/feed/old/2024.json", tok, `{"version":"https://jsonfeed.org/version/1.1","title":"Old","items":[]}`)
	const old = ORIGIN + "/feed/old/2024.json"
	// The feed was an ordinary file with an archive before the server kept it.
	doc := obj{"version": JSON_FEED_VERSION, "title": "Family", "next_url": old, "items": []any{obj{"id": "a", "content_text": "A"}}}
	eq(t, a.Put("/feed/family.json", tok, jsonEncode(doc)).Status, 201)
	doc["_pups"] = obj{"pupsControlled": true}
	eq(t, a.Put("/feed/family.json", tok, jsonEncode(doc)).Status, 200)
	r := changeFamily(a, tok, restrictTo(familyMembers...))
	eq(t, []any{r.Status, r.Obj()["error"]}, []any{409, "access_unsupported"})
	includes(t, r.Text, "2024.json")
	r = feedCreate(a, tok, "/feed/new.json", obj{"next_url": old, "_access": restrictTo()})
	eq(t, []any{r.Status, a.Ctx.Files.Read("/feed/new.json") == nil}, []any{409, true})
	a.Req("DELETE", "/feed/old/2024.json", H{"authorization": "Bearer " + tok}, "")
	eq(t, changeFamily(a, tok, restrictTo(familyMembers...)).Status, 200)
	eq(t, feedCreate(a, tok, "/feed/other.json", obj{"next_url": "https://elsewhere.example/2024.json", "_access": restrictTo()}).Status, 201, "another host")
}
