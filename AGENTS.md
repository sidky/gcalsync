# Repository Guidelines

## Project Structure

The root Go package contains the HTTP entry point in main.go, Google authentication and dashboard handlers in web.go, and the embedded template in home.html. Keep Firestore persistence in store.go, watch and queue handlers in jobs.go, pure decisions in planner.go and Calendar calls in sync.go. Use adjacent *_test.go files. Keep OpenSpec planning under openspec/ and review deploy.sh before cloud changes.

## Development and Testing

Use Go 1.27. Run `go mod download`, `go build .`, `go test ./...` and `go vet ./...` from the root. Run `go run .` for the offline login page. See README.md for emulator tests and opt-in live smoke tests.

Use the test framework’s file discovery conventions. Name test cases after observable behavior, such as `repeated_sync_does_not_duplicate_events`. Include cases for updated events, cancellations, and time zone changes. Use synthetic calendars for fixtures and keep live API tests opt-in. No coverage threshold is currently defined.

## Coding Style

Use the language’s standard formatter and its default indentation. Check in shared formatter and linter settings when adding those tools. Choose names that distinguish source and destination identifiers, such as `source_event_id` and `destination_event_id`.

## Commits and Pull Requests

Until a commit convention emerges, use short imperative subjects such as `Skip unchanged calendar events`. Keep each commit focused on one change.

Describe the behavior change, link any related issue, and list the checks you ran. Flag changes that could modify or delete existing events. Remove access tokens, calendar IDs, and private event details from logs and screenshots before sharing.
