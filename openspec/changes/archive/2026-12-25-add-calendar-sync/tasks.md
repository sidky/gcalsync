# Tasks

## 1. Service foundation

- [x] 1.1 Move the status handler to /healthz, add Go templates and update route tests.
- [x] 1.2 Configure Google clients, Firestore indexes, KMS, Secret Manager, Cloud Tasks, Scheduler and least-privilege service identities.
- [x] 1.3 Implement owner-scoped persistence and test isolation, concurrent default changes and lease recovery with the emulator.

## 2. Account management

- [x] 2.1 Implement Google login, offline grants, secure sessions, CSRF protection and logout. Test invalid callbacks and revoked credentials.
- [x] 2.2 Build the linked account list, account chooser, confirmation dialogs and default radios. Test duplicate links, cancellation and single-account behavior.
- [x] 2.3 Connect link completion to immediate sync and unlink to generation invalidation, default replacement and cleanup.

- [x] 2.4 Document shared Google client registration and test consent parameters and code exchange offline without Google credentials.

## 3. Calendar reconciliation

- [x] 3.1 Create synthetic fixtures and a pure Go planner for eligibility, all-day dates, DST, time zone changes, cancellations and recurrence exceptions.
- [x] 3.2 Test and implement pair routing, initial backlog, duplicate secondary events, default changes and both edit/delete conflict directions.
- [ ] 3.3 Implement paginated Calendar reads, direct missing-event checks, private metadata, conditional writes and safe series splitting. Test historical preservation.
  - Implemented and tested occurrence-level copies. Finite series use all pages. Open-ended series use a one-year window from the later of today and the series start.
  - Remaining work is native series splitting that retains editable recurrence rules and exceptions without changing historical instances.
- [x] 3.4 Persist pending writes, mappings and tombstones. Simulate crashes after insertion, stale ETags and repeated sync without duplication.
- [x] 3.5 Implement resumable unlink cleanup. Verify aged-out and primary-origin removal, secondary preservation and stale job rejection.

## 4. Operations and dashboard

- [x] 4.1 Register, validate, renew and stop push channels. Test early, duplicate, forged and late notifications.
- [x] 4.2 Implement authenticated task workers, retries, scheduled recovery and force refresh. Test missed notifications, partial scans and quota failures.
- [x] 4.3 Persist sanitized activity entries and retention settings in Firestore. Add dashboard reads, retention controls and pruning. Test cross-session persistence, owner isolation, concurrent appends, invalid limits, default 100 and immediate reduction.

## 5. Release checks

- [x] 5.1 Document Go setup, OAuth consent, deployment, maintenance and rollback in README.md and refresh AGENTS.md with the actual layout.
- [x] 5.2 Verify documented commands in a clean checkout, including go build . and go test ./... with no live credentials.
- [x] 5.3 Provide an opt-in smoke test with disposable accounts covering push delivery, conflict recovery, recurrence and destructive unlink behavior.
