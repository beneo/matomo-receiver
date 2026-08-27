#!/usr/bin/env bash
set -euo pipefail

readonly REGISTRY="registry.cn-hangzhou.aliyuncs.com/bugu-k12/matomo-receiver"
readonly PROJECT_ROOT="$(cd "$(dirname "$0")" && pwd)"
readonly REVISION="${1:-$(git -C "$PROJECT_ROOT" rev-parse --verify HEAD)}"

if [[ ! "$REVISION" =~ ^[0-9a-f]{40}$ ]]; then
    echo "revision must be a full 40-character Git SHA" >&2
    exit 2
fi

if [[ -n "$(git -C "$PROJECT_ROOT" status --porcelain)" ]]; then
    echo "refusing to build from a dirty worktree" >&2
    exit 2
fi

readonly IMAGE_TAG="$REGISTRY:git-$REVISION"

docker buildx build \
    --platform linux/amd64 \
    --build-arg "VERSION=$REVISION" \
    --label "org.opencontainers.image.revision=$REVISION" \
    --tag "$IMAGE_TAG" \
    --push \
    "$PROJECT_ROOT"

DIGEST="$(docker buildx imagetools inspect "$IMAGE_TAG" | awk '/^Digest:/ {print $2; exit}')"
if [[ ! "$DIGEST" =~ ^sha256:[0-9a-f]{64}$ ]]; then
    echo "image was pushed but its registry digest could not be resolved" >&2
    exit 1
fi

echo "IMAGE_TAG=$IMAGE_TAG"
echo "IMAGE_DIGEST_REF=$REGISTRY@$DIGEST"
