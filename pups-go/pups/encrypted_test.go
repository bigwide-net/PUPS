package pups

// Encrypted submissions: the JWE, what a wrong or missing key does, and what the server keeps to itself. A
// port of pups-php's tests/encrypted_test.php.

import (
	"crypto/aes"
	"crypto/cipher"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const secretFeed = "https://bob.example.net/enc/x.json"

// encryptFeed encrypts text as Encrypted Submissions says, with a header that change changes, and a tag of tagLength
// bytes.
func encryptFeed(t *testing.T, text, key string, change obj, tagLength int) string {
	t.Helper()
	secret, _ := fromB64url(key)
	block, err := aes.NewCipher(secret)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCMWithTagSize(block, tagLength)
	if err != nil {
		t.Fatal(err)
	}
	protected := b64url([]byte(jsonEncode(cfMerge(change, obj{"alg": "dir", "enc": "A256GCM", "cty": "application/feed+json"}))))
	iv := randomBytes(12)
	sealed := gcm.Seal(nil, iv, []byte(text), []byte(protected))
	n := len(sealed) - tagLength
	return jsonEncode(obj{"protected": protected, "iv": b64url(iv), "ciphertext": b64url(sealed[:n]), "tag": b64url(sealed[n:])})
}

func secretDoc(items ...any) string {
	return jsonEncode(obj{"version": "https://jsonfeed.org/version/1.1", "title": "A feed", "items": append([]any{}, items...)})
}

// serveSecret serves Bob's comment feed, encrypted with a new key. Returns the key.
func serveSecret(t *testing.T, a *TestApp, items ...any) string {
	t.Helper()
	key := randomToken()
	a.Web[secretFeed] = HTTPResult{Status: 200, Headers: map[string]string{"content-type": "application/json"}, Body: encryptFeed(t, secretDoc(items...)+"    ", key, nil, 16)}
	return key
}

// secretItem is Bob's comment, on the first post of the family unless target says otherwise.
func secretItem(html string, target ...string) obj {
	return obj{"id": "c-1", "authors": []any{obj{"name": "Bob"}}, "content_html": html,
		"_source": obj{"accounts": obj{"socialspec": "@bob.example.net"}, "inReplyTo": append(target, familyURL+"#first")[0]}}
}

// secretMention is the webmention with a key, or without one ("").
func secretMention(key string) F {
	f := F{"source", secretFeed + "#c-1", "target", familyURL + "#first"}
	if key != "" {
		f = append(f, "source_key", key)
	}
	return f
}

func sentStatus(t *testing.T, a *TestApp, res *Res) obj {
	t.Helper()
	eq(t, res.Status, 201, res.Text)
	processQueue(a.Ctx)
	return a.Get(cfLocal(res.Header("location"))).Obj()
}

// sendSecret sends the webmention and returns the status after the queue was worked through.
func sendSecret(t *testing.T, a *TestApp, key string) obj {
	t.Helper()
	return sentStatus(t, a, a.Post(cfComments, secretMention(key)))
}

func failureOf(body, key string) any {
	if e := try[*FetchError](func() { decryptedBody(secretFeed, body, key) }); e != nil {
		return e.Failure
	}
	return nil
}

func queuedJobs(a *TestApp) []string {
	files, _ := filepath.Glob(a.DataDir + "/mentions/queue/*.json")
	return files
}

// encrypted submissions: the test vector of Encrypted Submissions, and everything that isn't valid
func TestEncryptedVector(t *testing.T) {
	const key = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8"
	jwe := obj{
		"protected":  "eyJhbGciOiJkaXIiLCJlbmMiOiJBMjU2R0NNIiwiY3R5IjoiYXBwbGljYXRpb24vZmVlZCtqc29uIn0",
		"iv":         "ICEiIyQlJicoKSor",
		"ciphertext": "qRjQFR7rc2F0XnjsqWyAiaNzw7Pt8wyACpMJdmflLG5a-IB2_UxatDvMQKN6JT28i16A67gGDyKhDxJ4IsYo8fpPuW775Mes0BHLTt9_A0O2ugImm9nlcaE7p0RuQ-q5eiAMbOq0AWJEvogl_IWiZgLy6mCrpY1kPqBif5n-1kce3l_2T5pzwl-gjR5nUjLDr6tGRb_99OlfZZJJ77a14r-UUUawilnmktinn9YHKonWzuH5aePvHUvgzoTGGvOKw4NWNlSm5H91PZWez_OL7O0F1T7m_zO_IZ8pfGd0ay0cNE6rvU9f3HNE-7HJ1rAx6l-SqRMqJROeHyFVK1RY1g",
		"tag":        "u_LI2yVi64Vq3pq9xne1vg",
	}
	text := decryptedBody(secretFeed, jsonEncode(jwe), key)
	feed, _ := jsonDecodeString(text)
	eq(t, []any{len(text), cfAt(feed, "items", 0, "content_text")}, []any{256, "👍"})
	with := func(change obj) string { return jsonEncode(cfMerge(change, jwe)) }
	for _, k := range []string{"iv", "ciphertext", "tag"} {
		eq(t, failureOf(with(obj{k: "B" + str(jwe[k])[1:]}), key), "decryption-failed", k)
	}
	tag, _ := fromB64url(str(jwe["tag"]))
	eq(t, failureOf(with(obj{"tag": b64url(tag[:4])}), key), "decryption-failed", "a tag cut to 4 bytes")
	eq(t, failureOf(encryptFeed(t, "{}", key, nil, 12), key), "decryption-failed", "a tag made with 12 bytes")
	eq(t, failureOf(with(obj{"iv": b64url(randomBytes(16))}), key), "decryption-failed", "an iv of 16 bytes")
	eq(t, failureOf(jsonEncode(jwe), randomToken()), "decryption-failed", "another key")
	eq(t, failureOf(jsonEncode(jwe), ""), "source-key-missing")
	eq(t, failureOf(secretDoc(), key), "decryption-failed", "not encrypted")
	eq(t, failureOf(secretDoc(), ""), nil)
	for _, header := range []obj{{"zip": "DEF"}, {"crit": []any{"exp"}}, {"alg": "A256KW"}, {"enc": "A128GCM"}} {
		eq(t, failureOf(encryptFeed(t, "{}", key, header, 16), key), "encryption-unsupported", jsonEncode(header))
	}
	for k, v := range (obj{"recipients": []any{}, "encrypted_key": "x", "header": obj{"a": 1}, "unprotected": obj{"a": 1}}) {
		eq(t, failureOf(with(obj{k: v}), key), "encryption-unsupported", k)
	}
}

// encrypted submissions: feeds that take comments here say so, whatever an app writes, also those from before
func TestEncryptedAnnounced(t *testing.T) {
	a, tok := familySetup(t)
	encryption := func(path string) any { return cfAt(feedStored(a, path), "_submissions", "encryption") }
	const family = "/feed/family.json"
	eq(t, encryption(family), []any{"A256GCM"})
	doc := feedStored(a, family)
	doc["_submissions"] = cfMerge(obj{"encryption": []any{"ROT13"}}, cfSubmissions(obj{}, "full"))
	eq(t, a.Put(family, tok, jsonEncode(doc)).Status, 200)
	eq(t, encryption(family), []any{"A256GCM"})
	feedCreate(a, tok, "/feed/other.json", obj{"_submissions": obj{"url": "https://rm.example.org/c", "encryption": []any{"X"}}})
	eq(t, encryption("/feed/other.json"), []any{"X"}, "another receiver's")
	// A feed file from an older version, on the first request after the update.
	old := feedStored(a, family)
	delete(asObj(old["_submissions"]), "encryption")
	a.Ctx.Files.Write(family, jsonEncode(old))
	os.Remove(a.DataDir + "/encryption.json")
	a.Get("/")
	eq(t, encryption(family), []any{"A256GCM"})
}

// encrypted submissions: a member's comment, its edit and its deletion; nothing links to its source
func TestEncryptedComment(t *testing.T) {
	a, tok := familySetup(t)
	doc := feedStored(a, "/feed/family.json")
	doc["_submissions"] = cfSubmissions(obj{"allowEdit": true, "allowDelete": true}, "full")
	eq(t, a.Put("/feed/family.json", tok, jsonEncode(doc)).Status, 200)
	comments := func() []any { return asList(feedStored(a, "/feed/family/comments/0.json")["items"]) }
	eq(t, sendSecret(t, a, serveSecret(t, a, secretItem("<p>Our secret</p>")))["status"], "success")
	eq(t, []any{cfAt(comments(), 0, "content_html"), cfAt(comments(), 0, "_source", "accounts", "socialspec")}, []any{"<p>Our secret</p>", "@bob.example.net"})
	notContains(t, jsonEncode(comments()), secretFeed, "the source isn't published")
	item := asObj(cfInboxItems(a)[0])
	eq(t, []any{cfAt(item, "_inbox", "source"), cfAt(item, "_actions", "actions", 0, "url")}, []any{secretFeed + "#c-1", nil})
	notContains(t, str(item["content_html"]), secretFeed)

	// Anybody can send a webmention without the key or with a wrong one: it changes nothing.
	eq(t, sendSecret(t, a, "")["code"], "source-key-missing")
	eq(t, sendSecret(t, a, randomToken())["code"], "decryption-failed")
	eq(t, cfAt(comments(), 0, "content_html"), "<p>Our secret</p>")

	old := cfAt(comments(), 0, "date_published")
	eq(t, sendSecret(t, a, serveSecret(t, a, secretItem("<p>Our new secret</p>")))["status"], "success")
	eq(t, []any{len(comments()), cfAt(comments(), 0, "content_html"), cfAt(comments(), 0, "date_published")}, []any{1, "<p>Our new secret</p>", old})
	eq(t, sendSecret(t, a, serveSecret(t, a))["status"], "deleted")
	ok(t, a.Ctx.Files.Read("/feed/family/comments/0.json") == nil, "no comments left")
}

// encrypted submissions: only for the target they name, from members, one item per file
func TestEncryptedChecks(t *testing.T) {
	a, _ := familySetup(t)
	eq(t, sendSecret(t, a, serveSecret(t, a, secretItem("<p>Hi there</p>", familyURL+"#other")))["code"], "in-reply-to-mismatch")
	eq(t, sendSecret(t, a, serveSecret(t, a, secretItem("<p>Hi there</p>"), cfMerge(obj{"id": "c-2"}, secretItem("<p>Two</p>"))))["code"], "ambiguous-source")
	key := serveSecret(t, a, secretItem("<p>Hi there</p>"))
	a.Web["https://mallory.example.com/x.json"] = a.Web[secretFeed]
	eq(t, sentStatus(t, a, a.Post(cfComments, F{"source", "https://mallory.example.com/x.json#c-1", "target", familyURL + "#first", "source_key", key}))["code"], "restricted")
	post := func(v any) int {
		return a.Post(cfComments, F{"source", secretFeed + "#c-1", "target", familyURL + "#first", "source_key", v}).Status
	}
	for _, bad := range []string{"short", key + "=", key[:42], "+" + key[1:], ""} {
		eq(t, post(bad), 400, bad)
	}
	eq(t, post([]string{key, key}), 400, "twice")
	asJson := func(v any) *Res {
		return a.Req("POST", "/pups/comments", H{"content-type": "application/json"}, jsonEncode(obj{"source": secretFeed + "#c-1", "target": familyURL + "#first", "source_key": v}))
	}
	eq(t, asJson([]any{key}).Status, 400, "as a JSON array")
	eq(t, sentStatus(t, a, asJson(key))["status"], "success", "as JSON")
}

// encrypted submissions: a webmention with a wrong key doesn't replace the one that waits, and the key stays secret
func TestEncryptedPrivacy(t *testing.T) {
	a, _ := familySetup(t)
	Log.Reset()
	key := serveSecret(t, a, secretItem("<p>Nobody knows</p>"))
	for _, k := range []string{key, "", randomToken()} {
		eq(t, a.Post(cfComments, secretMention(k)).Status, 201)
	}
	jobs, secret := queuedJobs(a), 0
	eq(t, len(jobs), 3)
	for _, f := range jobs {
		if strings.Contains(readFileOr(f, ""), key) {
			st, err := os.Stat(f)
			ok(t, err == nil && st.Mode().Perm() == 0o600, "readable only by the server")
			secret++
		}
	}
	eq(t, secret, 1)
	processQueue(a.Ctx)
	eq(t, cfAt(feedStored(a, "/feed/family/comments/0.json"), "items", 0, "content_html"), "<p>Nobody knows</p>")
	log := strings.Join(Log.Lines, "\n")
	includes(t, log, "comment.member")
	notContains(t, log, key)
	notContains(t, log, "Nobody knows")
	eq(t, len(queuedJobs(a)), 0)

	// The status page quotes nothing.
	s := sendSecret(t, a, serveSecret(t, a, secretItem(`<p><a href="javascript:mysecret">x</a> <mysecret>y</mysecret></p>`)))
	eq(t, s["status"], "failure")
	notContains(t, jsonEncode(s), "mysecret")
	notContains(t, strings.Join(Log.Lines, "\n"), "mysecret")
	// A job that keeps crashing is dropped, and logged without its key.
	key = serveSecret(t, a, secretItem("<p>Hi there</p>"))
	a.Post(cfComments, secretMention(key))
	f := queuedJobs(a)[0]
	job := readJob(f)
	job.Attempts = MAX_ATTEMPTS
	writeJob(f, *job)
	processQueue(a.Ctx)
	log = strings.Join(Log.Lines, "\n")
	includes(t, log, "mention.dropped")
	notContains(t, log, key)
}

// encrypted submissions: are rated by the model only if the owner allows it
func TestEncryptedModeration(t *testing.T) {
	a, tok := familySetup(t)
	eq(t, changeFamily(a, tok, cfMerge(obj{"autoApprove": false}, restrictTo(familyMembers...))).Status, 200)
	calls := moderator(a, obj{"safe": 0.99}, 200, false)
	pg := saveModeration(a, F{"moderation_enabled", "1", "moderation_key", "sk-1"})
	includes(t, pg.Text, `name="moderation_encrypted" value="1">`)
	send := func() any { return sendSecret(t, a, serveSecret(t, a, secretItem("<p>Hi there</p>")))["status"] }
	eq(t, []any{send(), len(*calls)}, []any{"pending", 0})
	pg = saveModeration(a, F{"moderation_enabled", "1", "moderation_encrypted", "1"})
	includes(t, pg.Text, `name="moderation_encrypted" value="1" checked`)
	eq(t, cfInboxAction(a, str(cfInboxIds(a)[0]), "dismiss").Status, 200)
	eq(t, []any{send(), len(*calls)}, []any{"success", 1})
}

// encrypted submissions: a reaction counts, and the log doesn't say which
func TestEncryptedReaction(t *testing.T) {
	a, tok := familySetup(t)
	doc := feedStored(a, "/feed/family.json")
	asObj(asObj(doc["_submissions"])["policies"])["reactions"] = "👍🎉"
	eq(t, a.Put("/feed/family.json", tok, jsonEncode(doc)).Status, 200)
	Log.Reset()
	s := sendSecret(t, a, serveSecret(t, a, secretItem("🎉")))
	eq(t, []any{s["status"], s["reaction"]}, []any{"success", "🎉"})
	log := strings.Join(Log.Lines, "\n")
	includes(t, log, "reaction.counted")
	notContains(t, log, "reaction=")
}
