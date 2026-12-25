# account-management Specification

## Purpose

Define account management for the owner's linked calendars.

## Requirements

### Requirement: Sign-in and session isolation

The service SHALL provide Google login and logout and scope dashboard actions to the authenticated owner.

#### Scenario: A visitor opens the home page

- **WHEN** a visitor opens the home page
- **THEN** the page shows Google sign-in and hides account data

#### Scenario: Google consent for either account role

- **WHEN** a user starts primary sign-in or links a secondary in the deployed service
- **THEN** the service requests Google identity and offline Calendar event access using the registered web client and its callback URL

#### Scenario: The owner signs out

- **WHEN** the owner signs out
- **THEN** the session loses dashboard access and authorized background sync continues

### Requirement: Link accounts

The service SHALL list linked accounts, offer a Google account button and store secondary OAuth credentials in Firestore.

#### Scenario: A distinct secondary grants access

- **WHEN** a distinct secondary grants access
- **THEN** the dashboard lists it and an initial sync starts immediately

#### Scenario: The owner selects the primary or an already linked account

- **WHEN** the owner selects the primary or an already linked account
- **THEN** no duplicate link or new sync is created

### Requirement: Default selection

The service SHALL show one radio per link and maintain exactly one default whenever links exist.

#### Scenario: Only one secondary is linked

- **WHEN** only one secondary is linked
- **THEN** its radio is selected and disabled

#### Scenario: The owner selects another of several accounts

- **WHEN** the owner selects another of several accounts
- **THEN** a confirmation dialog appears and only confirmation changes the default for future events

### Requirement: Unlink control

The service SHALL provide an unlink button per account and warn about primary deletions before removal.

#### Scenario: The owner confirms removal of the default

- **WHEN** the owner confirms removal of the default
- **THEN** the account disappears, cleanup starts and another linked account becomes default if available

#### Scenario: The last account is removed

- **WHEN** the last account is removed
- **THEN** the owner has no default

### Requirement: Local browser testing

The local server SHALL support simulated sign-in without Google registration and real Google sign-in with a registered localhost callback. Both modes SHALL isolate data from production and disable calendar writes.

#### Scenario: Test linking from a browser

- **WHEN** a developer signs in locally and adds a secondary account
- **THEN** the dashboard shows the linked account without requiring an App Engine deployment
