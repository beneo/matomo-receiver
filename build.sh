#!/bin/bash
set -e

# 定义变量
IMAGE_NAME="matomo-receiver"
ALIYUN_REGISTRY="registry.cn-hangzhou.aliyuncs.com/bugu-k12"
VERSION="bgys_$(date +"%Y_%m_%d_%H_%M_%S")"
PLATFORM="linux/amd64"

echo "=========================================="
echo "  Building: $IMAGE_NAME:$VERSION"
echo "  Platform: $PLATFORM"
echo "=========================================="

# 使用 buildx 构建并推送 (指定 linux/amd64 架构)
docker buildx build \
    --platform $PLATFORM \
    -t $ALIYUN_REGISTRY/$IMAGE_NAME:$VERSION \
    -t $ALIYUN_REGISTRY/$IMAGE_NAME:latest \
    --push \
    .

echo ""
echo "=========================================="
echo "  Done!"
echo "=========================================="
echo ""
echo "版本: $ALIYUN_REGISTRY/$IMAGE_NAME:$VERSION"
echo "最新: $ALIYUN_REGISTRY/$IMAGE_NAME:latest"
echo ""
echo "部署命令:"
echo "  docker pull $ALIYUN_REGISTRY/$IMAGE_NAME:latest"
echo "  docker-compose up -d"
