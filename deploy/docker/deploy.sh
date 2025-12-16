#!/bin/bash
# =============================================================================
# matomo-receiver 构建和推送脚本
#
# 使用方法:
#   ./deploy.sh              # 使用 latest 标签
#   ./deploy.sh v1.0.0       # 使用指定标签
#   ./deploy.sh $(date +%Y%m%d_%H%M%S)  # 使用时间戳标签
# =============================================================================

set -e

REGISTRY="registry.cn-hangzhou.aliyuncs.com/bugu-k12/matomo-receiver"
TAG="${1:-latest}"
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
PROJECT_ROOT="$SCRIPT_DIR/../.."

echo "=============================================="
echo "  matomo-receiver Deploy Script"
echo "=============================================="
echo ""
echo "Registry: $REGISTRY"
echo "Tag:      $TAG"
echo "Project:  $PROJECT_ROOT"
echo ""

# Step 1: Build
echo "=== [1/3] Building image ==="
cd "$PROJECT_ROOT"
docker build -t "$REGISTRY:$TAG" .

# Step 2: Tag latest (if not already latest)
if [ "$TAG" != "latest" ]; then
    echo "=== [2/3] Tagging as latest ==="
    docker tag "$REGISTRY:$TAG" "$REGISTRY:latest"
fi

# Step 3: Push
echo "=== [3/3] Pushing to ACR ==="
docker push "$REGISTRY:$TAG"
if [ "$TAG" != "latest" ]; then
    docker push "$REGISTRY:latest"
fi

echo ""
echo "=============================================="
echo "  SUCCESS!"
echo "=============================================="
echo ""
echo "Image pushed: $REGISTRY:$TAG"
echo ""
echo "To deploy on server:"
echo "  docker pull $REGISTRY:$TAG"
echo "  docker-compose up -d"
echo ""
