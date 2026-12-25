# gcalsync

A Google App Engine Standard service for synchronizing the main Google Calendar of a primary account with the main calendars of its linked secondary accounts. The first linked account becomes the default. Initial sync also copies eligible existing primary events there. Changing the default affects future unpaired events.

Gmail reservations on secondary calendars appear as private, ordinary events on the primary calendar. The Gmail event controls the copy. Sync restores edited or deleted copies and removes them when Google cancels the source. Gmail reservations on the primary calendar stay there.

**Unlink deletes all paired primary events**, including older events and events created on the primary. Secondary originals remain. Logging out ends the browser session and leaves the background jobs running.

## Run the local browser app

Use Go 1.27, Java 21, Bash, curl and sha256sum. Leave BASE_URL unset. Run one mode at a time from the repository root. The launcher downloads and verifies the Firestore emulator on first use, starts it on 127.0.0.1:8787, then serves the app at **http://localhost:8080/**. Use localhost in the browser. Ctrl+C stops both processes. Each run starts with empty local data.

### Demo without Google credentials

```bash
bash dev.sh
```

Click **Sign in with demo account**, add two demo accounts and try default selection, log retention and logout. No Google project or client registration is needed.

### Real Google sign-in on localhost

1. In [Google Auth Platform](https://console.cloud.google.com/auth/clients), enable Google Calendar API for your project, configure the consent screen and add the primary and secondary addresses as test users if the app is in testing.
2. Create or reuse a **Web application** OAuth client. Add `http://localhost:8080/callback` as an authorized redirect URI. For another PORT, change the registered URI too. [Google allows HTTP for localhost redirects](https://developers.google.com/identity/protocols/oauth2/web-server).
3. Download the web client JSON, keep it outside the repository and point the launcher to it.

```bash
GOOGLE_OAUTH_FILE="$HOME/Downloads/client_secret.json" bash dev.sh google
```

Open http://localhost:8080/, sign in and click **Add Google account**. Each successful consent checks read-only access to the selected account's main calendar and adds an activity entry. Local mode discards Google tokens after the check. It needs no App Engine deployment, cloud Firestore database, KMS, Secret Manager, queue or webhook tunnel. Both local modes disable calendar sync, writes and unlink cleanup. Use the test deployment below for end-to-end synchronization.

## Local verification

Use Go 1.27 from the repository root. The Go module pins the dependencies. Leave BASE_URL unset for offline development.

```bash
go mod download
go build .
go test ./...
go vet ./...
go run .
```

Open http://localhost:8080/ for the login screen or /healthz for the status. Stop with Ctrl+C. With BASE_URL unset, cloud actions return HTTP 503. Set PORT to change the local port. For restricted workspaces use a writable GOCACHE and GOFLAGS=-buildvcs=false.

For integration tests, start a local Firestore emulator on 127.0.0.1:8787. The tests use the demo-gcalsync project, random document names and synthetic Calendar responses. All database tests skip when FIRESTORE_EMULATOR_HOST is unset.

```bash
FIRESTORE_EMULATOR_HOST=127.0.0.1:8787 go test -count=1 -v ./...
```

## Offline OAuth unit test

Run `go test -run TestGoogleOAuth -v .` without credentials, a cloud project or an emulator. The test checks the consent URL and exchanges a synthetic code with an in-memory token endpoint. It does not exercise real consent, ID token verification or Calendar access.

For live testing register **one Google OAuth Web application client** per environment. The same client handles primary login and every secondary account. OpenID Connect identifies the selected account. OAuth 2.0 grants the Calendar access needed after logout. The Google sign-in button also requires a [client ID](https://developers.google.com/identity/gsi/web/guides/get-google-api-clientid). See Google's [web server authorization guide](https://developers.google.com/identity/protocols/oauth2/web-server) for offline access.

## Deploy to App Engine

Run these commands in Bash from the repository root with the Google Cloud CLI installed. Sign in with `gcloud auth login` if needed. Use `gcloud config get-value project` to check your CLI default or `gcloud projects list` to find the project ID. The existing deployment uses **`gcal-sync-518720`**.

### Retrieve the existing deployment settings

Use the version receiving traffic on the default service. If traffic is split across versions, run `gcloud app versions list --project="$PROJECT" --service=default` and set `VERSION` to the intended version ID before running the remaining commands.

```bash
export PROJECT=gcal-sync-518720
VERSION=$(gcloud app versions list --project="$PROJECT" --service=default   --filter='traffic_split>0' --format='value(version.id)')
setting() {
  gcloud app versions describe "$VERSION" --project="$PROJECT" --service=default     --format="value(envVariables.$1)"
}
CLIENT_ID=$(setting CLIENT_ID)
BASE_URL=$(setting BASE_URL)
REGION=$(setting TASK_QUEUE | cut -d/ -f4)
export CLIENT_ID BASE_URL REGION
printf 'Project %s\nVersion %s\nClient ID %s\nBase URL %s\nRegion %s\nWrites %s\n' \
  "$PROJECT" "$VERSION" "$CLIENT_ID" "$BASE_URL" "$REGION" "$(setting ENABLE_WRITES)"
```

Check that all values are populated. The current origin is `https://gcal-sync-518720.uk.r.appspot.com` and the queue and KMS region is `us-east4`. Keep the existing region so the app can decrypt stored grants. The OAuth client ID is public. The client secret stays in Secret Manager.

### Configure primary sign-in

Create a private file named `sync-allowlist.json` outside the repository. Replace this example with the allowed primary Google subject IDs (the `sub` claim), as strings. For an existing deployment, use the document ID under Firestore's `owners` collection after checking the primary email. For a new account, obtain the subject from a verified Google ID token for that account.

```json
{"primary": ["123456789012345678901"]}
```

Only listed accounts can sign in to the cloud dashboard. They can link secondary accounts without adding them to the list. Local preview modes are unchanged. The cloud app reads the secret at startup and fails closed if it cannot load a valid, nonempty list.

For the first upload, set `PROJECT` and adjust the private file path as needed.

```bash
gcloud secrets create sync-allowlist --project="$PROJECT" \
  --replication-policy=automatic --data-file=/tmp/sync-allowlist.json
export ALLOWLIST_VERSION=1
```

For later deployments, reuse the pinned version from the existing deployment settings above.

```bash
ALLOWLIST_VERSION=$(setting ALLOWLIST_SECRET_VERSION | cut -d/ -f6)
export ALLOWLIST_VERSION
```

To change access, upload the edited file with `gcloud secrets versions add sync-allowlist --project="$PROJECT" --data-file=/tmp/sync-allowlist.json`. Set `ALLOWLIST_VERSION` to the new numeric version and redeploy. The new version rejects removed owners' sessions and skips their sync jobs. It preserves stored grants, links and events. Retire older app versions that could still serve requests under the old policy.

### Redeploy with sync enabled

Review `deploy.sh` before running it. It reapplies infrastructure and IAM settings, generates an App Engine descriptor, deploys the app and updates the hourly scheduler. Deploying bare `app.yaml` leaves the app unconfigured.

**This command enables event creation, editing and deletion on linked calendars.** Omitting `ENABLE_WRITES` defaults to `false` and pauses sync even if the previous version had writes enabled.

```bash
ENABLE_WRITES=true bash deploy.sh
```

After deployment, check the health endpoint and confirm the new version receives traffic. Open `$BASE_URL`, click **Force refresh**, then reload the dashboard to check **Activity**. The health check alone does not verify Calendar access.

```bash
curl -fsS "$BASE_URL/healthz"
gcloud app versions list --project="$PROJECT" --service=default
```

### First deployment in a new test project

Use a dedicated billed test project with App Engine Standard and a default Firestore Native database. Deny direct browser access to Firestore. Keep automatic single-field indexes enabled for activity Sequence and channel Generation. No composite indexes are required. Use a region supporting Cloud Tasks, Cloud Scheduler and KMS. Install and authenticate the Google Cloud CLI with project provisioning and service account impersonation permissions.

Set `PROJECT` to your new project ID. Choose a supported `REGION` for the queue, scheduler and KMS. Retrieve the App Engine origin from its default hostname. If using a custom domain, use its HTTPS origin without a trailing slash instead.

```bash
export PROJECT="your-test-project-id"
export REGION="us-east4"
BASE_URL="https://$(gcloud app describe --project="$PROJECT" --format='value(defaultHostname)')"
export BASE_URL
echo "$BASE_URL/callback"
```

Check the default database before deploying. The expected output is `FIRESTORE_NATIVE`.

```bash
gcloud firestore databases describe --project="$PROJECT" --database='(default)' --format='value(type)'
```

If the result is `DATASTORE_MODE`, the app cannot store login sessions using its Firestore client. Enabling the API or granting IAM roles does not switch modes. For an empty, dedicated Standard edition database with no Datastore consumers, [change its mode](https://docs.cloud.google.com/firestore/native/docs/manage-databases) to Firestore Native. For an existing Datastore application, keep its data intact and use a separate project for gcalsync.

1. Configure Google Auth Platform consent and add the disposable Google accounts as test users. In [Google Auth Platform → Clients](https://console.cloud.google.com/auth/clients), select the project and open or create a **Web application** client. Copy its Client ID and run `export CLIENT_ID="your-client-id.apps.googleusercontent.com"`. Register the exact HTTPS origin followed by /callback as the redirect URI. Request openid, email and https://www.googleapis.com/auth/calendar.events. Configure a public HTTPS domain for /push and complete any required Google domain and consent verification.
2. Enable Secret Manager and create a secret named sync-oauth with either the raw OAuth client secret or the downloaded Google Web application JSON as its latest version. The JSON web.client_id must match CLIENT_ID. Keep credentials outside the repository and out of shell history.
3. Follow **Configure primary sign-in** above. Export PROJECT, REGION, BASE_URL (HTTPS origin without a trailing slash), CLIENT_ID and ALLOWLIST_VERSION in the shell. Review deploy.sh before running it. It enables services, creates the sync-runtime and sync-jobs identities, grants scoped access, provisions a KMS key, queue, session TTL and hourly scheduler, and deploys the application. The deployer needs permission to act as both identities. Keep Google's service agent permissions for token delivery.
4. Run `bash deploy.sh` with ENABLE_WRITES unset. Verify /healthz, login, linking and channel registration. This deployment still stores grants and registers watches. Calendar mutations and unlink are disabled.
5. Only in the disposable project, run `ENABLE_WRITES=true bash deploy.sh` to allow event creation, editing and deletion. Click Force refresh, then reload the dashboard to view asynchronous results.

The runtime reads GOOGLE_CLOUD_PROJECT from App Engine. deploy.sh supplies the OAuth client ID, Secret Manager version, KMS key, Cloud Tasks queue, origin and authorized OIDC caller. The generated descriptor contains resource names only. Deploying bare app.yaml starts the unconfigured login screen.

## Operation and limits

- /push validates the watch token, channel and resource. /worker and /maintenance require Google OIDC tokens for the configured origin and job identity. The hourly sweep renews channels and repairs missed pushes. The queue retries failed jobs with backoff. An owner lease serializes jobs. A busy account change can be retried after sync.
- Firestore stores KMS-encrypted refresh tokens in owner records, separate identity claims, sessions, channels, and per-owner pairs and activity. Activity defaults to 100 entries. Changing the limit prunes existing entries. Protect Firestore and platform request logs, including OAuth callback query parameters.
- Each run uses a strict start cutoff of 168 hours ago. All-day starts use calendar-local midnight. Edits to summary, description, location, times and time zones propagate. Secondary changes win conflicts. Copies omit guests and conference data. Secondary Gmail reservations are imported as private copies. Other non-default event types are skipped. Verify permissions before editing shared events.
- Ordinary events have no upper bound. Finite recurring series are expanded into individual occurrences. Open-ended series are expanded through one year from today or the first occurrence, whichever is later. The service does not split or recreate native series. Changing a series can generate many writes. Check large calendars against quotas. Failed scans restart from page one. Completed pair writes survive retries. Jobs have a six-minute processing budget.
- If a grant is revoked, reconnect the affected account. An unavailable calendar can delay the whole owner's refresh. Check queue retries and watch expiration after outages.

## Opt-in live smoke test

Use only empty disposable accounts P, A and B. Never use personal or work calendars for this destructive test.

1. Seed P with a future event and a ten-day-old event. Seed A and B with identical future events. Link A then B. Expect two distinct copies on P, one copy of P's future event on A and no historical copy.
2. Change the default to B. Create a new event on P. Verify push delivery to B only. Edit the earlier P event and check A. Repeat Force refresh and check for duplicates.
3. Pause the sync queue. Edit both sides of a pair, resume and verify the secondary wins. Repeat with competing edit and deletion in both directions.
4. Create a daily series spanning the cutoff and move one future occurrence across a daylight-saving transition. Verify older occurrences remain untouched. Cancel an eligible occurrence and verify its copy disappears.
5. Confirm the scheduled sweep repairs a missed notification. Reduce retention to two, log out and log back in. Verify only the two newest entries remain.
6. Unlink B. Verify its paired primary events disappear, B retains originals and A becomes default. Unlink A and verify no default remains.

## Rollback

Pause the scheduler and queue, allow in-flight work to finish, and redeploy with ENABLE_WRITES=false. Keep Firestore mappings and the encryption key. Stop or let outstanding channels expire with workers paused. Restore the prior App Engine version if needed. Rolling back code cannot restore deleted calendar events.
