#!/usr/bin/env bash
# Provision and deploy music-playlisting on GCP.
#
# Prereqs: gcloud authenticated, a project selected, and these secrets created
# in Secret Manager (see README "Secrets"):
#   beatport-client-id, beatport-client-secret,
#   apple-team-id, apple-key-id, apple-private-key, apple-music-user-token
#
# Usage: PROJECT_ID=my-proj REGION=us-central1 ./deploy/deploy.sh
set -euo pipefail

PROJECT_ID="${PROJECT_ID:?set PROJECT_ID}"
REGION="${REGION:-us-central1}"
SERVICE="${SERVICE:-music-playlisting}"
CHARTS="${BEATPORT_CHARTS:-0:Global}"
SCHEDULE="${SCHEDULE:-0 9 * * *}"   # daily 09:00; Beatport charts update daily
TZ_NAME="${TZ_NAME:-America/New_York}"

RUN_SA="${SERVICE}-run@${PROJECT_ID}.iam.gserviceaccount.com"
SCHED_SA="${SERVICE}-scheduler@${PROJECT_ID}.iam.gserviceaccount.com"

gcloud config set project "$PROJECT_ID"

gcloud services enable run.googleapis.com cloudbuild.googleapis.com \
  artifactregistry.googleapis.com secretmanager.googleapis.com \
  firestore.googleapis.com cloudscheduler.googleapis.com

# Firestore (Native mode) holds playlist IDs and the track match cache.
gcloud firestore databases describe --database="(default)" >/dev/null 2>&1 || \
  gcloud firestore databases create --location="$REGION" --type=firestore-native

# Service accounts.
gcloud iam service-accounts describe "$RUN_SA" >/dev/null 2>&1 || \
  gcloud iam service-accounts create "${SERVICE}-run" --display-name="${SERVICE} runtime"
gcloud iam service-accounts describe "$SCHED_SA" >/dev/null 2>&1 || \
  gcloud iam service-accounts create "${SERVICE}-scheduler" --display-name="${SERVICE} scheduler invoker"

gcloud projects add-iam-policy-binding "$PROJECT_ID" \
  --member="serviceAccount:$RUN_SA" --role=roles/datastore.user --condition=None >/dev/null

for s in beatport-client-id beatport-client-secret apple-team-id apple-key-id apple-private-key apple-music-user-token; do
  gcloud secrets add-iam-policy-binding "$s" \
    --member="serviceAccount:$RUN_SA" --role=roles/secretmanager.secretAccessor >/dev/null
done

# Build from source with Cloud Build and deploy. Private service; max one
# instance so two syncs never race on the same playlists.
gcloud run deploy "$SERVICE" \
  --source=. \
  --region="$REGION" \
  --service-account="$RUN_SA" \
  --no-allow-unauthenticated \
  --max-instances=1 \
  --concurrency=1 \
  --cpu=1 --memory=256Mi \
  --timeout=900 \
  --set-env-vars="BEATPORT_CHARTS=${CHARTS},SYNC_MODE=${SYNC_MODE:-append},APPLE_STOREFRONT=${APPLE_STOREFRONT:-us}" \
  --set-secrets="BEATPORT_CLIENT_ID=beatport-client-id:latest,BEATPORT_CLIENT_SECRET=beatport-client-secret:latest,APPLE_TEAM_ID=apple-team-id:latest,APPLE_KEY_ID=apple-key-id:latest,APPLE_PRIVATE_KEY=apple-private-key:latest,APPLE_MUSIC_USER_TOKEN=apple-music-user-token:latest"

URL="$(gcloud run services describe "$SERVICE" --region="$REGION" --format='value(status.url)')"

gcloud run services add-iam-policy-binding "$SERVICE" --region="$REGION" \
  --member="serviceAccount:$SCHED_SA" --role=roles/run.invoker >/dev/null

# Cloud Scheduler -> POST /sync with an OIDC token.
if gcloud scheduler jobs describe "${SERVICE}-sync" --location="$REGION" >/dev/null 2>&1; then
  verb=update
else
  verb=create
fi
gcloud scheduler jobs "$verb" http "${SERVICE}-sync" \
  --location="$REGION" \
  --schedule="$SCHEDULE" --time-zone="$TZ_NAME" \
  --uri="${URL}/sync" --http-method=POST \
  --oidc-service-account-email="$SCHED_SA" --oidc-token-audience="$URL" \
  --attempt-deadline=900s --max-retry-attempts=2

echo "Deployed: $URL"
echo "Trigger a sync now: gcloud scheduler jobs run ${SERVICE}-sync --location=$REGION"
