#!/bin/bash

set -e

echo "=== Matomo Receiver 集成测试 ==="
echo ""

# 检查依赖服务
echo "1. 检查依赖服务..."
if ! redis-cli ping > /dev/null 2>&1; then
    echo "❌ Redis 未运行"
    exit 1
fi
echo "✓ Redis 运行正常"

if ! docker exec starrocks mysql -h127.0.0.1 -P9030 -uroot -e "SELECT 1" > /dev/null 2>&1; then
    echo "❌ StarRocks 未运行"
    exit 1
fi
echo "✓ StarRocks 运行正常"

if ! lsof -i :8080 | grep LISTEN > /dev/null 2>&1; then
    echo "❌ Matomo Receiver 服务未运行（端口 8080）"
    echo "请先启动服务器"
    exit 1
fi
echo "✓ Matomo Receiver 服务运行正常"

echo ""
echo "2. 运行集成测试..."
echo ""

cd "$(dirname "$0")/.."

# 运行测试（不使用 -short，会执行集成测试）
go test -v ./test -timeout 30m

echo ""
echo "=== 测试完成 ==="
