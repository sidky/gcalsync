# Proposal

## Why

People managing several Google accounts need one calendar where they can see and edit events without manually copying changes or sharing events across secondary accounts.

## What Changes

- **BREAKING** Replace the root status page with Google sign-in and a dashboard. Move the service check to /healthz.
- Link secondary Google accounts, sync immediately, and let the owner choose a default for new primary events.
- Mirror eligible events in both directions within each account pair. Keep duplicates distinct, hide provenance and resolve conflicts in favor of the secondary.
- Apply a rolling seven-day lookback to initial, push, scheduled and manual sync.
- Unlink accounts and delete their mapped events from the primary. Automatically replace an unlinked default when possible.
- Store activity logs and preferences in Firestore and show recent activity with configurable retention and a default of 100 entries.

## Capabilities

### New Capabilities

- `account-management` covers login, dashboard, account linking, default selection and unlinking.
- `calendar-sync` covers event eligibility, identity, routing, conflict resolution and cleanup.
- `sync-operations` covers watch channels, refresh jobs and activity history.

### Modified Capabilities

None.

## Impact

Extends the existing Go App Engine Standard service with Google OAuth, Calendar API access, Firestore, background tasks and scheduled maintenance. Sync can create, overwrite and delete real events. Initial sync can copy existing primary events to the first secondary. Unlinking can delete even primary-origin events paired with that account. Show these consequences before consent.
