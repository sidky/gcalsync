#!/usr/bin/env bash
# Run in a dedicated project after creating App Engine, Firestore and OAuth credentials.
set -euo pipefail
: "${PROJECT:?}" "${REGION:?}" "${BASE_URL:?}" "${CLIENT_ID:?}" "${ALLOWLIST_VERSION:?}"
[[ "$ALLOWLIST_VERSION" =~ ^[1-9][0-9]*$ ]]
[[ "$BASE_URL" =~ ^https://[a-zA-Z0-9.-]+$ && "$CLIENT_ID" =~ ^[a-zA-Z0-9.-]+$ ]]
runtime="sync-runtime@$PROJECT.iam.gserviceaccount.com"
caller="sync-jobs@$PROJECT.iam.gserviceaccount.com"
function cloud_command() { gcloud --project="$PROJECT" "$@"; }
cloud_command services enable calendar-json.googleapis.com firestore.googleapis.com cloudkms.googleapis.com secretmanager.googleapis.com cloudtasks.googleapis.com cloudscheduler.googleapis.com iam.googleapis.com appengine.googleapis.com cloudbuild.googleapis.com
database_type=$(cloud_command firestore databases describe --database='(default)' --format='value(type)')
if [[ "$database_type" != FIRESTORE_NATIVE ]]; then
  echo "Deployment stopped. The default database in $PROJECT uses $database_type. gcalsync requires Firestore Native mode. See README.md." >&2
  exit 1
fi
for name in sync-runtime sync-jobs; do
  cloud_command iam service-accounts describe "$name@$PROJECT.iam.gserviceaccount.com" >/dev/null 2>&1 ||
    cloud_command iam service-accounts create "$name"
done
cloud_command kms keyrings describe sync --location="$REGION" >/dev/null 2>&1 ||
  cloud_command kms keyrings create sync --location="$REGION"
keyopts=(--location="$REGION" --keyring=sync)
cloud_command kms keys describe grants "${keyopts[@]}" >/dev/null 2>&1 ||
  cloud_command kms keys create grants "${keyopts[@]}" --purpose=encryption
cloud_command kms keys add-iam-policy-binding grants "${keyopts[@]}" --member="serviceAccount:$runtime" --role=roles/cloudkms.cryptoKeyEncrypterDecrypter
cloud_command secrets add-iam-policy-binding sync-allowlist --member="serviceAccount:$runtime" --role=roles/secretmanager.secretAccessor
cloud_command secrets add-iam-policy-binding sync-oauth --member="serviceAccount:$runtime" --role=roles/secretmanager.secretAccessor
cloud_command projects add-iam-policy-binding "$PROJECT" --member="serviceAccount:$runtime" --role=roles/datastore.user
cloud_command iam service-accounts add-iam-policy-binding "$caller" --member="serviceAccount:$runtime" --role=roles/iam.serviceAccountUser
cloud_command tasks queues describe sync --location="$REGION" >/dev/null 2>&1 ||
  cloud_command tasks queues create sync --location="$REGION" --max-attempts=12 --min-backoff=10s --max-backoff=600s --max-concurrent-dispatches=5
cloud_command tasks queues add-iam-policy-binding sync --location="$REGION" --member="serviceAccount:$runtime" --role=roles/cloudtasks.enqueuer
cloud_command firestore fields ttls update Expires --collection-group=sessions --enable-ttl --async
config=$(mktemp ./sync-XXXXXXXX.yaml)
trap 'unlink "$config"' EXIT
cat app.yaml > "$config"
printf '\n' >> "$config"
cat >> "$config" <<END
service_account: $runtime
env_variables:
  BASE_URL: "$BASE_URL"
  ALLOWLIST_SECRET_VERSION: "projects/$PROJECT/secrets/sync-allowlist/versions/$ALLOWLIST_VERSION"
  CLIENT_ID: "$CLIENT_ID"
  CLIENT_SECRET_VERSION: "projects/$PROJECT/secrets/sync-oauth/versions/latest"
  KMS_KEY: "projects/$PROJECT/locations/$REGION/keyRings/sync/cryptoKeys/grants"
  TASK_QUEUE: "projects/$PROJECT/locations/$REGION/queues/sync"
  TASK_CALLER: "$caller"
  ENABLE_WRITES: "${ENABLE_WRITES:-false}"
END
cloud_command app deploy "$config"
mode=create
cloud_command scheduler jobs describe sync --location="$REGION" >/dev/null 2>&1 && mode=update
cloud_command scheduler jobs "$mode" http sync --location="$REGION" --schedule="0 * * * *" --uri="$BASE_URL/maintenance" --http-method=POST --oidc-service-account-email="$caller" --oidc-token-audience="$BASE_URL"
