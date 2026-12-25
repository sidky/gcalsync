# Design

## Context

The Go 1.27 App Engine Standard service currently serves a single status message. Calendar watches must continue after the browser closes. Each Google identity contributes its main calendar. A primary owns an isolated set of links.

## Goals / Non-Goals

Support bidirectional editing, deterministic conflict resolution and recovery from missed notifications. Keep the UI server-rendered with Go templates. Exclude arbitrary subcalendar selection, cross-secondary forwarding and attendee management.

## Decisions

### Identity and storage

Register one Google OAuth 2.0 Web application client per environment. Reuse it for primary sign-in and secondary linking. OpenID Connect identifies the Google account. OAuth authorization grants Calendar access for background sync. A Google Identity Services button would still require a client ID. Exercise request construction and code exchange offline with synthetic credentials and an in-memory HTTP transport. Keep token validation enabled in the application.

Use Google authorization code flow with OpenID Connect, offline Calendar event access, PKCE, single-use state and nonce. Validate issuer, audience, expiry and subject. Bind link callbacks to the initiating owner and session, use account selection and never replace the signed-in identity during linking. Use opaque server sessions with Secure, HttpOnly, SameSite cookies and CSRF protection for mutations. Logout ends the session while sync continues.

Key Firestore owners by Google subject. Store default link, retention and job lease on the owner. Use subcollections for grants, links, pairs, pending writes and activity. Encrypt refresh credentials for both roles with Cloud KMS, restrict server IAM, keep OAuth client secrets in Secret Manager and retain an existing refresh token when Google omits it. Mark revoked grants for reauthorization. Never treat access failures as deletions. Reject overlapping account roles across active sync groups to prevent indirect loops.

### Local browser testing

The dev launcher binds to loopback and uses a fresh Firestore emulator namespace. Demo mode provides synthetic accounts without registration. Google mode reads a Web client JSON file and redirects to http://localhost:8080/callback. Verify identity and read-only Calendar access, discard tokens and skip all background work. Keep the deployed offline authorization flow unchanged.

### Eligibility and comparison

Capture T once per run. Include starts strictly after T minus 168 hours, with no future cutoff. Interpret all-day dates at local midnight in the calendar zone. For cancellation use the last known start. Freeze aged-out pairs and keep their mappings. Recheck eligibility on moves. A move outside the window suspends propagation until eligible again.

Page through [Calendar events.list](https://developers.google.com/workspace/calendar/api/v3/reference/events/list) with timeMin, showDeleted and unexpanded series. Filter starts locally because timeMin bounds event end. For recurring events evaluate occurrence starts, including exceptions keyed by originalStartTime. Preserve recurrence rules for wholly eligible series. Split ongoing series at the boundary for future changes, retaining historical occurrences and respecting counts, exclusions and time zones. Defer and report any series edit that cannot safely preserve history. Never expand an infinite series without a bound.

### Reconciliation

Keep a pure Go planner separate from Calendar and Firestore adapters. Serialize work per owner with a renewable lease and generation checks. Read all calendars before planning. For each pair store both calendar-scoped event IDs, link generation, normalized last successful state per side, start, ETags and deletion markers. Index both directions. Compare title, description, location, start/end, zones, all-day dates, recurrence and cancellation. Preserve unrelated fields. Do not clone attendees or conference credentials. Report unsupported or unwritable events.

1. Resolve mapped pairs first. Fetch missing counterparts directly before inferring cancellation. Ignore equal states and echoes. Propagate one-sided changes. If both diverge, apply the secondary state including deletion. Recreate a deleted primary with a fresh ID if the secondary edit wins.
2. Import every unmapped eligible secondary event separately. Route unmapped eligible primary events to the current default, including the initial backlog. Pin the chosen link before writing. Leave unmatched primary events alone when no default exists.
3. Reserve a durable operation and destination ID before insertion. Add an opaque pair reference in [private extended properties](https://developers.google.com/workspace/calendar/api/guides/extended-properties) on copies. Recover uncertain writes by ID and reference before retrying. Never route an unresolved copy as new. Use conditional writes with ETags, reread on precondition failure and checkpoint only confirmed outcomes. Retain tombstones to suppress stale deliveries.

### Delivery and removal

Register HTTPS [push channels](https://developers.google.com/workspace/calendar/api/guides/push) for both roles before initial reconciliation. Persist a pending channel ID and random token before registration to handle early sync notifications. Validate token, channel and resource binding, then durably enqueue Cloud Tasks work and acknowledge quickly. Coalesce bursts with a dirty flag and rerun if changes arrive during processing. Use authenticated worker and hourly Cloud Scheduler routes. Renew before expiration with overlap, reconcile all owners for missed notifications and retry transient failures with bounded exponential backoff. Checkpoint large scans across tasks.

Serialize unlink with writes. Disable the link, advance its generation and elect a replacement in a Firestore transaction. Stop its watch, discard its credentials and retain a cleanup job. Delete only verified primary counterparts for that generation, including aged-out and primary-origin mappings. Preserve secondary originals. Quarantine pending cleanup IDs from default routing and block relink until cleanup succeeds. Retry failures and show progress. Stop the primary watch when no links remain.

### Activity logs in Firestore

Store each log entry as a Firestore document at `owners/{ownerId}/activity/{entryId}`. Store `logRetention` (default 100) and `lastLogSequence` on `owners/{ownerId}`. In one Firestore transaction, increment the owner's sequence and create the entry with its sequence, server timestamp, operation, outcome and safe counts. Exclude credentials, calendar IDs and event content.

The dashboard backend queries only the signed-in owner's activity subcollection, ordered by descending sequence and limited to the owner's retention setting. This preserves history across sessions and App Engine instances.

Log retention changes with the selected limit. Serialize trimming with appends and preference changes, deleting oldest entries in batches and resuming interrupted cleanup. Limit reads immediately to the newest N.

## Risks / Trade-offs

Full scans simplify the moving cutoff and conflict checks but consume quota. Track page counts and backoff. Calendar writes across accounts cannot be atomic. Pending operations and reconciliation repair partial progress. Test recurrence splits and cancellation conflicts against disposable accounts before enabling production writes.

## Rollout and rollback

Provision Firestore, KMS, secrets, OAuth redirect URLs, watches, queue and scheduler in a test project. Verify with synthetic calendars and an opt-in live smoke test. Enable writes behind a deployment flag. To roll back, disable writes, pause scheduled and queued jobs, stop watches and restore the previous service version. Preserve pair records for recovery. Deployment rollback cannot undo prior calendar edits.
