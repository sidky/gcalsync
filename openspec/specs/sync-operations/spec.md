# sync-operations Specification

## Purpose

Define sync operations for the owner's linked calendars.

## Requirements

### Requirement: Push delivery

The service SHALL watch both primary and secondary calendars and authenticate notifications before queuing reconciliation.

#### Scenario: A valid notification arrives twice

- **WHEN** a valid notification arrives twice
- **THEN** the calendars converge without duplicate events

#### Scenario: A channel token is invalid

- **WHEN** a channel token is invalid
- **THEN** no work is queued

#### Scenario: A channel approaches expiry

- **WHEN** a channel approaches expiry
- **THEN** a replacement is registered before expiry

### Requirement: Refresh and recovery

The service SHALL offer a force refresh button and a protected periodic reconciliation endpoint.

#### Scenario: The owner requests refresh

- **WHEN** the owner requests refresh
- **THEN** all active links for that owner are reconciled using normal sync rules

#### Scenario: A notification is missed

- **WHEN** a notification is missed
- **THEN** the next successful scheduled reconciliation applies the change

#### Scenario: A grant expires and cannot be refreshed

- **WHEN** a grant expires and cannot be refreshed
- **THEN** the dashboard requests reauthorization and no missing events are inferred from the failure

### Requirement: Activity history

The service SHALL store activity entries and each owner's positive integer retention preference in Firestore, defaulting to 100 entries. It SHALL display only the signed-in owner's retained entries in a read-only log text box.

#### Scenario: Activity persists across sessions

- **WHEN** an owner signs back in on a different app instance
- **THEN** the dashboard loads that owner's retained entries and retention setting from Firestore, newest entries first

#### Scenario: A 101st entry arrives at default settings

- **WHEN** a 101st entry arrives at default settings
- **THEN** only the newest 100 remain stored and visible

#### Scenario: The owner lowers the limit to 20

- **WHEN** the owner lowers the limit to 20
- **THEN** the change is logged with the new limit and storage and display retain at most the newest 20 entries

#### Scenario: An operation fails

- **WHEN** an operation fails
- **THEN** the owner sees a sanitized outcome without credentials, calendar IDs or event contents
