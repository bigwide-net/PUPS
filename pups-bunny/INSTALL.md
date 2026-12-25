# Installing pups-bunny

These steps set up your Personal Upload Server on Bunny.net. You need:

- a Bunny.net account,
- a domain whose DNS you can change, e.g. `tim.example.com`,
- [Node.js](https://nodejs.org) 20 or later, to build the script once.

It takes about 15 minutes.

## 1. Build the script

```
git clone https://github.com/bigwide-net/PUPS.git
cd PUPS/pups-bunny                                    # the libraries it needs are in ../lib
npm install
npm run build
```

This creates one file, `dist/index.js`. That file is the whole server.

## 2. Create a storage zone

1. In the Bunny dashboard, click **+ Add** at the bottom of the menu and choose **Storage Zone** (under *Delivery*).
2. Pick a name, e.g. `tim-pups`, and a main region close to you. Leave replication off.

Don't click **Connect Pull Zone** on the zone's pages, and leave the zone out of every pull zone: the server's own data lives in it, and a pull zone would make it readable.

## 3. Create the Edge Script

1. Click **+ Add** again and choose **Script** (under *Edge Platform*).
2. Choose **Deploy and edit on Bunny.net** (**Deploy With bunny.net**).
3. Fill in the form:
   - **Script name**: e.g. `pups`;
   - **Type**: **Standalone**;
   - **Bunny Database**: **No database**;
   - **Bunny Storage**: **Use existing**, and pick the storage zone from step 2. Bunny then gives the script the zone's name, region, hostname and access key;
   - **Script Template**: any, e.g. *Default standalone*. Its code gets replaced.
4. Click **Add Script**. In the code editor that opens, replace the example code with the contents of `dist/index.js`, then save and publish.

## 4. Configure the script

In the script's environment settings (**Env Configuration**) you see the storage zone's variables and its access key, which Bunny added in step 3. Leave them as they are, and add the **variable**

| Name | Value |
| --- | --- |
| `OWNER_HOST` | your domain, e.g. `tim.example.com` |

and the **secret**

| Name | Value |
| --- | --- |
| `BOOTSTRAP_SECRET` | a random text of at least 16 characters. You need it once, in step 6 |

Publish the script again so it picks up the settings.

<details>
<summary>Without the connection to the storage zone</summary>

If you chose **No storage** in step 3, set the storage zone yourself. Its **Access** page, tab **API / HTTP**, shows what you need:

| Name | Kind | Value |
| --- | --- | --- |
| `STORAGE_ZONE` | variable | the storage zone name, e.g. `tim-pups` |
| `STORAGE_HOST` | variable | the hostname of the **Storage Zone Region Endpoint**: for `https://storage.bunnycdn.com/tim-pups` (Frankfurt) that is `storage.bunnycdn.com`, for New York `ny.storage.bunnycdn.com` |
| `STORAGE_ACCESS_KEY` | secret | the **Password** under **Access Key**, not the *Read-only password* |

These take precedence over the variables of a connected zone.

</details>

## 5. Connect your domain

Bunny created a pull zone for the script. Open it (**CDN**, or the script's **Hostnames** tab):

1. Add your domain, e.g. `tim.example.com`, as a **custom hostname**.
2. At your DNS provider, add a **CNAME** record from your domain to the pull zone's hostname, e.g. `pups-123.b-cdn.net`. For a bare domain like `example.com`, use Bunny DNS or a provider that supports CNAME flattening (ALIAS).
3. Back in Bunny, **activate the free SSL certificate** for the hostname and enable **Force SSL**.
4. Under **Caching**, set the cache expiration time to **Respect origin Cache-Control**. Don't add rules that cache your files: apps rely on reading the latest version.
5. Under **Edge Rules**, add a rule that keeps your private files out of the cache (the pull zone may otherwise hand a cached private file, or a cached "not found", to the next request):
   - Action: **Override Cache Time**, `0` seconds.
   - Conditions: **Request URL**, match any of `*/pups/private/*`, `*/appdata/*/private/*`, `*/feed.json` and `*/feed/*`. The last two are for [restricted feeds](README.md#feeds), which only their members can read.

   The `*` at the start makes the rule apply both under `/files/` and at the domain root.

## 6. Set up your account

Open `https://tim.example.com/pups/setup` (with your domain) and:

1. enter the bootstrap secret from step 4,
2. register a passkey, or choose a password (at least 12 characters).

`https://tim.example.com/pups/setup#<bootstrap secret>` fills in the secret for you; treat that link like the secret itself. You can also start in an app that supports PUPS: enter your domain there, and signing in leads you through the setup first.

Done. The welcome page then checks that apps can find your server, and asks whether your domain should get a homepage that shows your profile, posts and pages (webpup). One click installs it. Without it, `https://tim.example.com/` forwards to the owner pages. You can change your mind later on the page **Homepage** (`https://tim.example.com/pups/homepage`), which also explains how to use a page of your own.

You can now connect apps. Manage them at `https://tim.example.com/pups/apps`. Mentions and comments from other sites land in your inbox; the page *Apps* shows how many there are.

## If something doesn't work

| Symptom | Fix |
| --- | --- |
| "Server misconfigured" | The script found no storage zone. Check that it is connected (the script's **Bunny Storage** settings) or set it yourself (step 4), and publish again. The page lists the variables with `STORAGE` in their name that the script sees; if the zone is connected and this still happens, please report that list. |
| "Setup not possible" | `BOOTSTRAP_SECRET` is missing or shorter than 16 characters. |
| Errors mentioning Bunny Storage and HTTP 401 | Wrong access key or hostname. If you set them yourself: use the zone's *Password*, not the read-only one, and the hostname of its region endpoint. If the zone is connected, please report it, with the names of the storage variables. |
| The page keeps redirecting | Please report it: the pull zone doesn't pass on that the request used HTTPS ([Open questions](README.md#open-questions)). |
| Apps can't upload | Please report it with the app's error message. PUT and DELETE through the pull zone aren't tested on Bunny yet. |

This version hasn't been tested on Bunny yet; see [Open questions](README.md#open-questions) in the README. Every report from a first installation helps.

## Updating

Run `git pull`, then `npm install && npm run build`, paste the new `dist/index.js` into the script's code editor and publish. Your data and settings stay.

With the [Bunny CLI](https://docs.bunny.net/cli), `bunny scripts deploy dist/index.js <script id>` uploads and publishes it instead of the copy and paste.

## More options

An auth subdomain, a storage quota, your own well-known paths, and an existing website behind the server: see [Configuration](README.md#configuration) in the README.
