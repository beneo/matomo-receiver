# StarRocks 本地连接方式

## Docker 容器管理

### 启动 StarRocks 容器
```bash
docker start starrocks
```

### 停止 StarRocks 容器
```bash
docker stop starrocks
```

### 查看容器状态
```bash
docker ps -a | grep starrocks
```

### 查看容器日志
```bash
docker logs starrocks --tail 100
```

---

## 连接方式

### 方式 1: Docker Exec（推荐，无需本地 MySQL 客户端）

#### 基本连接
```bash
docker exec -i starrocks mysql -h 127.0.0.1 -P 9030 -uroot
```

#### 执行单个 SQL
```bash
docker exec -i starrocks mysql -h 127.0.0.1 -P 9030 -uroot matomo -e "SHOW TABLES;"
```

#### 执行多个 SQL
```bash
docker exec -i starrocks mysql -h 127.0.0.1 -P 9030 -uroot matomo << 'EOF'
SELECT COUNT(*) FROM log_visit;
SELECT COUNT(*) FROM log_link_visit_action;
EOF
```

#### 执行 SQL 文件
```bash
docker exec -i starrocks mysql -h 127.0.0.1 -P 9030 -uroot matomo < /path/to/script.sql
```

---

### 方式 2: 本地 MySQL 客户端（需要兼容的客户端）

#### 使用 MySQL 8.0 之前的客户端
```bash
mysql -h 127.0.0.1 -P 9030 -uroot matomo
```

#### 解决 MySQL 8.0+ 客户端的认证插件问题
如果遇到 `mysql_native_password` 插件错误，使用以下方法：

**方法 1: 使用 Docker**（最简单）
```bash
docker exec -it starrocks mysql -h 127.0.0.1 -P 9030 -uroot matomo
```

**方法 2: 使用 mycli**（更友好的客户端）
```bash
# 安装 mycli
brew install mycli

# 连接
mycli -h 127.0.0.1 -P 9030 -uroot matomo
```

**方法 3: 使用 DBeaver/DataGrip 等 GUI 工具**
- Host: 127.0.0.1
- Port: 9030
- Username: root
- Password: (空)
- Database: matomo

---

### 方式 3: Go 代码连接

```go
import (
    "database/sql"
    _ "github.com/go-sql-driver/mysql"
)

// DSN 格式
dsn := "root@tcp(127.0.0.1:9030)/matomo"

// 建立连接
db, err := sql.Open("mysql", dsn)
if err != nil {
    log.Fatal(err)
}
defer db.Close()

// 测试连接
if err := db.Ping(); err != nil {
    log.Fatal(err)
}
```

---

## 常用端口

| 端口 | 用途 |
|------|------|
| 9030 | MySQL 协议（查询） |
| 8030 | HTTP 协议（Stream Load） |
| 8040 | BE 服务端口 |

---

## 快速测试连接

### 测试脚本
```bash
#!/bin/bash
# test_starrocks.sh

echo "=== Testing StarRocks Connection ==="

# 1. 检查容器状态
echo "1. Checking container status..."
docker ps | grep starrocks || (echo "Container not running!" && exit 1)

# 2. 测试连接
echo "2. Testing connection..."
docker exec -i starrocks mysql -h 127.0.0.1 -P 9030 -uroot -e "SELECT 'Connection OK!' as status, VERSION() as version;"

# 3. 检查数据库
echo "3. Checking matomo database..."
docker exec -i starrocks mysql -h 127.0.0.1 -P 9030 -uroot -e "SHOW DATABASES;" | grep matomo || echo "Database 'matomo' not found!"

# 4. 检查表
echo "4. Checking tables..."
docker exec -i starrocks mysql -h 127.0.0.1 -P 9030 -uroot matomo -e "SHOW TABLES;"

echo "=== Test Complete ==="
```

### 使用方法
```bash
chmod +x test_starrocks.sh
./test_starrocks.sh
```

---

## 环境变量配置

### 在 .env 文件中
```bash
# StarRocks 连接
STARROCKS_DSN=root@tcp(127.0.0.1:9030)/matomo

# Stream Load（高性能写入）
STARROCKS_FE_HTTP=127.0.0.1:8030
STARROCKS_WRITE_MODE=stream_load
```

### 在代码中使用
```go
import "github.com/beneo/matomo-receiver/internal/config"

cfg := config.Load()
// cfg.StarRocksDSN = "root@tcp(127.0.0.1:9030)/matomo"
```

---

## 常见问题

### Q1: 容器启动失败
```bash
# 查看日志
docker logs starrocks

# 重新创建容器
docker rm starrocks
docker run -d --name starrocks \
  -p 9030:9030 \
  -p 8030:8030 \
  -p 8040:8040 \
  starrocks/allin1-ubuntu:3.5-latest
```

### Q2: 连接被拒绝（Connection refused）
```bash
# 等待容器完全启动（可能需要 10-20 秒）
sleep 15

# 检查端口是否监听
lsof -i:9030
```

### Q3: 认证插件错误（mysql_native_password）
**解决方案**：使用 `docker exec` 方式连接（见方式 1）

### Q4: 数据库不存在
```bash
# 创建数据库
docker exec -i starrocks mysql -h 127.0.0.1 -P 9030 -uroot -e "CREATE DATABASE IF NOT EXISTS matomo;"
```

---

## Shell 函数快捷方式

在 `~/.zshrc` 或 `~/.bashrc` 中添加：

```bash
# StarRocks 快捷命令
alias sr-start='docker start starrocks'
alias sr-stop='docker stop starrocks'
alias sr-status='docker ps | grep starrocks'
alias sr-logs='docker logs starrocks --tail 100 -f'

# StarRocks SQL 命令
sr-sql() {
    docker exec -i starrocks mysql -h 127.0.0.1 -P 9030 -uroot matomo -e "$1"
}

# 使用示例
# sr-sql "SELECT COUNT(*) FROM log_visit;"
```

重新加载配置：
```bash
source ~/.zshrc  # 或 source ~/.bashrc
```

---

## 性能优化建议

### 连接池配置（Go）
```go
db.SetMaxOpenConns(100)        // 最大打开连接数
db.SetMaxIdleConns(10)         // 最大空闲连接数
db.SetConnMaxLifetime(time.Hour) // 连接最大生命周期
```

### Stream Load 配置
```bash
# 环境变量
STREAM_LOAD_COMPRESSION=true        # 启用 GZIP 压缩
STREAM_LOAD_TIMEOUT_MS=30000        # 超时时间 30 秒
STREAM_LOAD_MAX_RETRIES=3           # 最大重试次数
```

---

## 参考资料

- [StarRocks 官方文档](https://docs.starrocks.io/)
- [Docker Hub - StarRocks](https://hub.docker.com/r/starrocks/allin1-ubuntu)
- [MySQL Protocol](https://dev.mysql.com/doc/dev/mysql-server/latest/page_protocol_basics.html)
