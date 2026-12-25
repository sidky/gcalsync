# calendar-sync Specification

## Purpose

Define calendar sync for the owner's linked calendars.

## Requirements

### Requirement: Rolling eligibility

The service SHALL apply the same exclusive seven-day start cutoff to every sync trigger.

#### Scenario: An initial or subsequent run starts at T

- **WHEN** an initial or subsequent run starts at T
- **THEN** events starting at or before T minus 168 hours are skipped and later starts are eligible

#### Scenario: A cancellation lacks start data

- **WHEN** a cancellation lacks start data
- **THEN** the stored start determines eligibility

#### Scenario: A series spans the cutoff

- **WHEN** a series spans the cutoff
- **THEN** eligible occurrences sync without rewriting older occurrences

### Requirement: Secondary imports

The service SHALL mirror eligible secondary creations, edits and deletions on the primary without visible source labels.

#### Scenario: Two secondaries contain identical events

- **WHEN** two secondaries contain identical events
- **THEN** two separately mapped primary copies appear with unchanged descriptions

#### Scenario: One secondary changes an event time zone and later cancels it

- **WHEN** one secondary changes an event time zone and later cancels it
- **THEN** only its primary counterpart changes zone and then disappears

### Requirement: Primary routing

The service SHALL send eligible new primary events to the default and edits or deletions only to their mapped secondary.

#### Scenario: The first default becomes available

- **WHEN** the first default becomes available
- **THEN** each eligible unpaired primary event is copied there once

#### Scenario: The default changes and a previously mapped primary event is edited or deleted

- **WHEN** the default changes and a previously mapped primary event is edited or deleted
- **THEN** only its original secondary receives the edit or deletion

#### Scenario: A primary copy created by sync is observed again

- **WHEN** a primary copy created by sync is observed again
- **THEN** no secondary receives a new copy

### Requirement: Conflict resolution

The service SHALL use secondary state whenever both sides changed since their last successful sync.

#### Scenario: Both sides edit the same event differently

- **WHEN** both sides edit the same event differently
- **THEN** the secondary version replaces the primary version

#### Scenario: The primary deletes while the secondary edits

- **WHEN** the primary deletes while the secondary edits
- **THEN** the primary event is recreated from the secondary

#### Scenario: The secondary deletes while the primary edits

- **WHEN** the secondary deletes while the primary edits
- **THEN** the primary event is removed

### Requirement: Scoped cleanup

The service SHALL remove all primary events paired to an unlinked account regardless of age or origin and leave secondary events intact.

#### Scenario: A link is removed while another link has a matching event

- **WHEN** a link is removed while another link has a matching event
- **THEN** only the removed link’s primary events disappear and none are exported to the replacement default
