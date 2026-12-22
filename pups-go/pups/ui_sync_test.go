package pups

// The owner-page files copied from pups-ui (scripts/sync-shared.sh) must be up to date (pups-php's
// tests/ui_sync_test.php).

import (
	"os"
	"testing"
)

// pups-ui: the copies of owner.css, owner.js and texts.json match pups-ui, if it is checked out
func TestUISync(t *testing.T) {
	ui := "../../lib/pups-ui"
	if !isFile(ui + "/texts.json") {
		t.Skip("pups-ui is not checked out next to pups-go")
	}
	for from, to := range map[string]string{"public/pups/assets/sun.svg": "assets/sun.svg", "public/pups/assets/owner.css": "assets/owner.css",
		"public/pups/assets/owner.js": "assets/owner.js", "texts.json": "texts.json"} {
		want, _ := os.ReadFile(ui + "/" + from)
		got, _ := os.ReadFile("shared/" + to)
		ok(t, want != nil && string(want) == string(got), to+" is out of date: run go generate ./...")
		ok(t, string(sharedFile(to)) == string(want), to+" is embedded out of date: run go generate ./... and build again")
	}
}
